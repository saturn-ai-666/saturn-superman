package traffic

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Filter is a mitmproxy-style flow matcher. It is intentionally separate
// from Query so the UI can compile a search once and reuse it for every live
// refresh without reparsing the expression.
type Filter func(Request) bool

// StreamFilter is the raw TCP/UDP counterpart of Filter. It uses the same
// boolean grammar, but evaluates the fields that exist on StreamFlow rather
// than inventing HTTP headers or status codes.
type StreamFilter func(StreamFlow) bool

// ParseFilter supports mitmproxy's HTTP flow filter vocabulary used by the
// Superman traffic panel. In particular, ~s means a flow with a response and
// ~c matches the response status code. The old `~s 2xx` spelling is accepted
// as a compatibility alias for `~c 2xx`.
//
// Whitespace between terms is treated as conjunction.
func ParseFilter(expr string) (Filter, error) {
	tokens, err := filterTokens(expr)
	if err != nil {
		return nil, err
	}
	if len(tokens) == 0 {
		return func(Request) bool { return true }, nil
	}
	p := filterParser{tokens: tokens}
	f, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.pos != len(tokens) {
		return nil, fmt.Errorf("traffic: unexpected filter token %q", tokens[p.pos])
	}
	return f, nil
}

type filterParser struct {
	tokens []string
	pos    int
}

func (p *filterParser) parseOr() (Filter, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.take("|") {
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		l := left
		left = func(r Request) bool { return l(r) || right(r) }
	}
	return left, nil
}

func (p *filterParser) parseAnd() (Filter, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for p.pos < len(p.tokens) && p.tokens[p.pos] != ")" && p.tokens[p.pos] != "|" {
		if p.take("&") {
			if p.pos == len(p.tokens) {
				return nil, fmt.Errorf("traffic: filter ends after &")
			}
		}
		right, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		l := left
		left = func(r Request) bool { return l(r) && right(r) }
	}
	return left, nil
}

func (p *filterParser) parseUnary() (Filter, error) {
	if p.take("!") {
		f, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return func(r Request) bool { return !f(r) }, nil
	}
	if p.take("(") {
		f, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		if !p.take(")") {
			return nil, fmt.Errorf("traffic: missing closing parenthesis")
		}
		return f, nil
	}
	if p.pos >= len(p.tokens) {
		return nil, fmt.Errorf("traffic: expected filter term")
	}
	term := p.tokens[p.pos]
	p.pos++
	if strings.HasPrefix(term, "~") {
		name := strings.ToLower(term)
		if name == "~q" {
			return func(r Request) bool { return r.Method != "" && r.Status == 0 }, nil
		}
		if name == "~r" || name == "~s" {
			// Older Superman builds documented `~s STATUS`. Keep accepting it
			// while making a bare ~s match a response like mitmproxy.
			if name == "~s" && p.pos < len(p.tokens) && !filterOperator(p.tokens[p.pos]) && !strings.HasPrefix(p.tokens[p.pos], "~") {
				value := p.tokens[p.pos]
				p.pos++
				return statusFilter(value)
			}
			return func(r Request) bool { return r.Status != 0 }, nil
		}
		if name == "~websocket" || name == "~ws" {
			return func(r Request) bool { return r.WebSocket }, nil
		}
		switch name {
		case "~all":
			return func(Request) bool { return true }, nil
		case "~e", "~error":
			return func(r Request) bool { return r.Failed }, nil
		case "~marked":
			return func(r Request) bool { return strings.TrimSpace(r.Note) != "" }, nil
		case "~comment":
			return nil, fmt.Errorf("traffic: %s needs a value", term)
		case "~http":
			return func(r Request) bool { return strings.HasPrefix(strings.ToUpper(r.Protocol), "HTTP/") }, nil
		case "~http2":
			return func(r Request) bool { return strings.Contains(strings.ToUpper(r.Protocol), "HTTP/2") }, nil
		case "~http3":
			return func(r Request) bool { return strings.Contains(strings.ToUpper(r.Protocol), "HTTP/3") }, nil
		case "~tls":
			return func(r Request) bool { return r.TLS != nil || strings.HasPrefix(strings.ToUpper(r.Protocol), "TLS") }, nil
		case "~tcp":
			return func(r Request) bool {
				return strings.EqualFold(r.Protocol, "TCP") || strings.HasPrefix(strings.ToUpper(r.Protocol), "TCP/")
			}, nil
		case "~udp":
			return func(r Request) bool {
				return strings.EqualFold(r.Protocol, "UDP") || strings.HasPrefix(strings.ToUpper(r.Protocol), "UDP/")
			}, nil
		case "~dns":
			return func(r Request) bool {
				return strings.Contains(strings.ToLower(r.Protocol), "dns") || strings.Contains(strings.ToLower(r.Host), "dns")
			}, nil
		case "~replay":
			return func(r Request) bool { return r.Replayed }, nil
		case "~a":
			re, err := compileFilterRegexp(`\.(?:css|gif|ico|jpe?g|js|png|svg|woff2?)(?:$|[?#])`)
			if err != nil {
				return nil, err
			}
			return func(r Request) bool { return re.MatchString(r.URL) }, nil
		}
		if p.pos >= len(p.tokens) {
			return nil, fmt.Errorf("traffic: %s needs a value", term)
		}
		value := p.tokens[p.pos]
		p.pos++
		return filterTerm(name, value)
	}
	return regexpFilter(term)
}

func filterTerm(name, value string) (Filter, error) {
	switch name {
	case "~m":
		return regexpValueFilter(value, func(r Request) string { return r.Method })
	case "~u":
		return regexpValueFilter(value, func(r Request) string { return r.URL })
	case "~d":
		return regexpValueFilter(value, func(r Request) string { return r.Host })
	case "~h", "~hq", "~hs":
		re, err := compileFilterRegexp(value)
		if err != nil {
			return nil, err
		}
		return func(r Request) bool {
			headers := r.Headers
			if name == "~hs" {
				headers = r.ResponseHeaders
			} else if name == "~h" {
				headers = append(append([]Header(nil), r.Headers...), r.ResponseHeaders...)
			}
			for _, h := range headers {
				line := h.Name + ": " + h.Value
				if re.MatchString(line) || re.MatchString(strings.ReplaceAll(line, " ", "")) {
					return true
				}
			}
			return false
		}, nil
	case "~c":
		return statusFilter(value)
	case "~src":
		return regexpValueFilter(value, func(r Request) string { return r.Client.String() })
	case "~dst":
		return regexpValueFilter(value, func(r Request) string { return r.Host })
	case "~t", "~tq", "~ts":
		return regexpValueFilter(value, func(r Request) string {
			if name == "~tq" {
				return r.RequestType
			}
			if name == "~ts" {
				return r.ResponseType
			}
			return r.RequestType + "\n" + r.ResponseType
		})
	case "~b", "~bq", "~bs":
		re, err := compileFilterRegexp(value)
		if err != nil {
			return nil, err
		}
		return func(r Request) bool {
			if name != "~bs" && re.Match(r.filterRequestBody) {
				return true
			}
			return name != "~bq" && re.Match(r.filterResponseBody)
		}, nil
	case "~comment", "~marker", "~meta":
		return regexpValueFilter(value, func(r Request) string { return r.Note })
	default:
		return nil, fmt.Errorf("traffic: unsupported filter term %s", name)
	}
}

func regexpFilter(value string) (Filter, error) {
	re, err := compileFilterRegexp(value)
	if err != nil {
		return nil, err
	}
	return func(r Request) bool {
		return re.MatchString(r.URL)
	}, nil
}

func regexpValueFilter(value string, valueOf func(Request) string) (Filter, error) {
	re, err := compileFilterRegexp(value)
	if err != nil {
		return nil, err
	}
	return func(r Request) bool { return re.MatchString(valueOf(r)) }, nil
}

func compileFilterRegexp(value string) (*regexp.Regexp, error) {
	if strings.HasPrefix(value, "(?") {
		return regexp.Compile(value)
	}
	return regexp.Compile("(?i)" + value)
}

func statusFilter(value string) (Filter, error) {
	value = strings.TrimSpace(value)
	if len(value) == 3 && value[1:] == "xx" {
		class := int(value[0] - '0')
		if class < 1 || class > 5 {
			return nil, fmt.Errorf("traffic: invalid status class %q", value)
		}
		return func(r Request) bool { return r.Status/100 == class }, nil
	}
	if strings.Contains(value, "-") {
		parts := strings.SplitN(value, "-", 2)
		lo, err1 := strconv.Atoi(parts[0])
		hi, err2 := strconv.Atoi(parts[1])
		if err1 != nil || err2 != nil || lo > hi {
			return nil, fmt.Errorf("traffic: invalid status range %q", value)
		}
		return func(r Request) bool { return r.Status >= lo && r.Status <= hi }, nil
	}
	want, err := strconv.Atoi(value)
	if err != nil {
		return nil, fmt.Errorf("traffic: invalid status %q", value)
	}
	return func(r Request) bool { return r.Status == want }, nil
}

func filterTokens(expr string) ([]string, error) {
	var out []string
	for i := 0; i < len(expr); {
		if strings.ContainsRune(" \t\r\n", rune(expr[i])) {
			i++
			continue
		}
		if strings.ContainsRune("!&|()", rune(expr[i])) {
			out = append(out, expr[i:i+1])
			i++
			continue
		}
		start := i
		if expr[i] == '"' || expr[i] == '\'' {
			quote := expr[i]
			i++
			start = i
			for i < len(expr) && expr[i] != quote {
				i++
			}
			if i == len(expr) {
				return nil, fmt.Errorf("traffic: unterminated filter quote")
			}
			out = append(out, expr[start:i])
			i++
			continue
		}
		for i < len(expr) && !strings.ContainsRune(" \t\r\n!&|()", rune(expr[i])) {
			i++
		}
		out = append(out, expr[start:i])
	}
	return out, nil
}

func (p *filterParser) take(token string) bool {
	if p.pos < len(p.tokens) && p.tokens[p.pos] == token {
		p.pos++
		return true
	}
	return false
}

func filterOperator(token string) bool {
	switch token {
	case "!", "&", "|", "(", ")":
		return true
	default:
		return false
	}
}

// ParseStreamFilter parses the mitmproxy-style selectors that make sense for
// raw TCP/UDP flows. HTTP-only predicates are intentionally rejected instead
// of silently matching the wrong stream.
func ParseStreamFilter(expr string) (StreamFilter, error) {
	tokens, err := filterTokens(expr)
	if err != nil {
		return nil, err
	}
	if len(tokens) == 0 {
		return func(StreamFlow) bool { return true }, nil
	}
	p := streamFilterParser{tokens: tokens}
	f, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.pos != len(tokens) {
		return nil, fmt.Errorf("traffic: unexpected stream filter token %q", tokens[p.pos])
	}
	return f, nil
}

type streamFilterParser struct {
	tokens []string
	pos    int
}

func (p *streamFilterParser) parseOr() (StreamFilter, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.take("|") {
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		l := left
		left = func(s StreamFlow) bool { return l(s) || right(s) }
	}
	return left, nil
}

func (p *streamFilterParser) parseAnd() (StreamFilter, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for p.pos < len(p.tokens) && p.tokens[p.pos] != ")" && p.tokens[p.pos] != "|" {
		if p.take("&") && p.pos == len(p.tokens) {
			return nil, fmt.Errorf("traffic: stream filter ends after &")
		}
		right, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		l := left
		left = func(s StreamFlow) bool { return l(s) && right(s) }
	}
	return left, nil
}

func (p *streamFilterParser) parseUnary() (StreamFilter, error) {
	if p.take("!") {
		f, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return func(s StreamFlow) bool { return !f(s) }, nil
	}
	if p.take("(") {
		f, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		if !p.take(")") {
			return nil, fmt.Errorf("traffic: missing closing stream filter parenthesis")
		}
		return f, nil
	}
	if p.pos >= len(p.tokens) {
		return nil, fmt.Errorf("traffic: expected stream filter term")
	}
	term := strings.ToLower(p.tokens[p.pos])
	p.pos++
	if !strings.HasPrefix(term, "~") {
		return streamRegexpFilter(term)
	}
	switch term {
	case "~all":
		return func(StreamFlow) bool { return true }, nil
	case "~tcp":
		return func(s StreamFlow) bool { return strings.EqualFold(s.Network, "tcp") }, nil
	case "~udp":
		return func(s StreamFlow) bool { return strings.EqualFold(s.Network, "udp") }, nil
	case "~e", "~error":
		return func(s StreamFlow) bool { return s.Failed }, nil
	case "~marked", "~comment":
		if term == "~marked" {
			return func(s StreamFlow) bool { return strings.TrimSpace(s.Note) != "" }, nil
		}
		return streamValueTerm(term, p)
	case "~q":
		return func(s StreamFlow) bool { return s.Received == 0 }, nil
	case "~r", "~s":
		return func(s StreamFlow) bool { return s.Received > 0 }, nil
	case "~src", "~dst", "~d", "~meta":
		return streamValueTerm(term, p)
	default:
		return nil, fmt.Errorf("traffic: unsupported stream filter term %s", term)
	}
}

func streamValueTerm(term string, p *streamFilterParser) (StreamFilter, error) {
	if p.pos >= len(p.tokens) || filterOperator(p.tokens[p.pos]) || strings.HasPrefix(p.tokens[p.pos], "~") {
		return nil, fmt.Errorf("traffic: %s needs a value", term)
	}
	value := p.tokens[p.pos]
	p.pos++
	re, err := compileFilterRegexp(value)
	if err != nil {
		return nil, err
	}
	return func(s StreamFlow) bool {
		switch term {
		case "~src":
			return re.MatchString(s.Client.String())
		case "~dst", "~d":
			return re.MatchString(s.Destination)
		case "~meta", "~comment":
			return re.MatchString(s.Note)
		default:
			return false
		}
	}, nil
}

func streamRegexpFilter(value string) (StreamFilter, error) {
	re, err := compileFilterRegexp(value)
	if err != nil {
		return nil, err
	}
	return func(s StreamFlow) bool {
		return re.MatchString(s.Network) || re.MatchString(s.Destination) || re.MatchString(s.Note)
	}, nil
}

func (p *streamFilterParser) take(token string) bool {
	if p.pos < len(p.tokens) && p.tokens[p.pos] == token {
		p.pos++
		return true
	}
	return false
}
