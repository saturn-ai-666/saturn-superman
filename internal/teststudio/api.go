package teststudio

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// APIRequest is a single interface check entered in Superman's Test Studio.
// It deliberately uses the desktop's HTTP client: this is an explicit API
// test, while phone traffic capture remains the source of truth for requests
// made by the app itself.
type APIRequest struct {
	Method         string
	URL            string
	Headers        map[string]string
	Body           string
	ExpectedStatus int
	Timeout        time.Duration
}

// APIResult is bounded so a large response cannot make the desktop UI
// unresponsive or consume unbounded memory.
type APIResult struct {
	Passed      bool
	Status      int
	StatusText  string
	Duration    time.Duration
	Headers     []string
	ContentType string
	Body        string
	BodyCut     bool
	Error       string
}

const apiBodyMax = 2 << 20

// RunAPI executes an explicit HTTP/HTTPS interface check. WebSocket traffic
// is intentionally not sent through this helper; it is shown from the live
// phone proxy as frames, preserving the app's actual handshake and payloads.
func RunAPI(ctx context.Context, req APIRequest) APIResult {
	started := time.Now()
	out := APIResult{}
	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = http.MethodGet
	}
	u, err := url.Parse(strings.TrimSpace(req.URL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		out.Error = "请输入有效的 HTTP/HTTPS 地址"
		out.Duration = time.Since(started)
		return out
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	if timeout > 2*time.Minute {
		timeout = 2 * time.Minute
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var body io.Reader
	if req.Body != "" && method != http.MethodGet && method != http.MethodHead {
		body = strings.NewReader(req.Body)
	}
	request, err := http.NewRequestWithContext(callCtx, method, u.String(), body)
	if err != nil {
		out.Error = err.Error()
		out.Duration = time.Since(started)
		return out
	}
	for name, value := range req.Headers {
		if strings.TrimSpace(name) != "" {
			request.Header.Set(name, value)
		}
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		out.Error = err.Error()
		out.Duration = time.Since(started)
		return out
	}
	defer response.Body.Close()
	out.Status, out.StatusText, out.ContentType = response.StatusCode, response.Status, response.Header.Get("Content-Type")
	for name, values := range response.Header {
		for _, value := range values {
			out.Headers = append(out.Headers, name+": "+value)
		}
	}
	data, readErr := io.ReadAll(io.LimitReader(response.Body, apiBodyMax+1))
	if readErr != nil {
		out.Error = fmt.Sprintf("读取响应失败：%v", readErr)
	}
	if len(data) > apiBodyMax {
		data = data[:apiBodyMax]
		out.BodyCut = true
	}
	out.Body = string(data)
	want := req.ExpectedStatus
	if want == 0 {
		want = http.StatusOK
	}
	out.Passed = out.Error == "" && response.StatusCode == want
	out.Duration = time.Since(started)
	return out
}

// ValidateAPIRequest is used by callers that want to reject an empty form
// before starting a goroutine.
func ValidateAPIRequest(req APIRequest) error {
	if strings.TrimSpace(req.URL) == "" {
		return errors.New("接口地址不能为空")
	}
	return nil
}
