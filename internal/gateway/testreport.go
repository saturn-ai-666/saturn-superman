package gateway

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/saturn-ai-666/saturn-superman/internal/teststudio"
	"github.com/saturn-ai-666/saturn-superman/internal/traffic"
)

type TestFinding struct {
	Field     string `json:"field" jsonschema:"Name of the field or test case."`
	Observed  string `json:"observed,omitempty" jsonschema:"Actual UI text or behavior observed in the task. Leave empty without evidence."`
	Expected  string `json:"expected,omitempty" jsonschema:"Expected text or behavior from the test specification, for non-API checks."`
	RequestID string `json:"request_id,omitempty" jsonschema:"Captured request ID from phone_traffic with bodies=true, without the # prefix."`
	JSONPath  string `json:"json_path,omitempty" jsonschema:"Exact response JSON path, e.g. $.data.quote[0].lastPrice. For an API status check, omit this path."`
	Verdict   string `json:"verdict,omitempty" jsonschema:"pass, fail, or unverified. Use unverified for missing evidence or uncertain field mappings."`
	Note      string `json:"note,omitempty" jsonschema:"Short non-sensitive explanation, including any display rounding or uncertainty. No headers or response bodies."`
}

type testReportRow struct {
	TestFinding
	APIValue string `json:"api_value,omitempty"`
	Endpoint string `json:"endpoint,omitempty"`
	HTTP     int    `json:"http_status,omitempty"`
}

const testReportStep = "test_report"

var testingIntent = regexp.MustCompile(`(?i)测试|回归|验收|校验|验证|比对|検証|テスト|\b(test(?:ing|s)?|qa|regression|verify|validate|assert|compare)\b`)

func IsTestTask(text string) bool { return testingIntent.MatchString(text) }

func reportText(text string, max int) string {
	return cutText(traffic.RedactText(strings.TrimSpace(text)), max)
}

func TestSummary(text string) string {
	if index := reportMarkup.FindStringIndex(text); index != nil {
		text = text[:index[0]]
	}
	return reportText(text, 600)
}

var reportMarkup = regexp.MustCompile("(?i)```\\s*html|<!doctype\\b|<(?:html|head|body|table|script|style|section|div|h[1-6])\\b")

func (g *Gateway) testReportRows(lease *lease, findings []TestFinding) []testReportRow {
	var rows []testReportRow
	for _, finding := range findings[:min(len(findings), 80)] {
		finding.Field = reportText(finding.Field, 120)
		if finding.Field == "" {
			continue
		}
		finding.Observed = reportText(finding.Observed, 300)
		finding.Expected = reportText(finding.Expected, 300)
		finding.Note = reportText(finding.Note, 400)
		finding.RequestID = strings.TrimPrefix(reportText(finding.RequestID, 40), "#")
		finding.JSONPath = reportText(finding.JSONPath, 240)
		row := testReportRow{TestFinding: finding}
		if row.Verdict != "pass" && row.Verdict != "fail" {
			row.Verdict = "unverified"
		}
		if row.RequestID != "" || row.JSONPath != "" {
			request, ok := lease.testRequests[row.RequestID]
			if !ok || !g.trafficOn[lease.dev.id] || g.trafficBlocked(lease.dev.id, request.Host) {
				row.RequestID, row.JSONPath, row.Verdict = "", "", "unverified"
				row.Note = ""
			} else {
				row.Endpoint, row.HTTP = reportEndpoint(request), request.Status
				if row.JSONPath == "" && row.HTTP > 0 {
					row.APIValue = fmt.Sprint(row.HTTP)
				} else {
					row.APIValue = g.testResponseValue(request, row.JSONPath)
				}
				if row.APIValue == "" || (row.Observed == "" && row.Expected == "") {
					row.Verdict = "unverified"
				}
			}
		} else if row.Observed == "" || row.Expected == "" {
			row.Verdict = "unverified"
		}
		rows = append(rows, row)
	}
	return rows
}

func reportEndpoint(request traffic.Request) string {
	parsed, err := url.Parse(request.URL)
	if err != nil || parsed.Host == "" {
		return ""
	}
	parsed.User, parsed.RawQuery, parsed.Fragment, parsed.ForceQuery = nil, "", "", false
	return reportText(request.Method+" "+parsed.String(), 500)
}

func (g *Gateway) testResponseValue(request traffic.Request, path string) string {
	if !strings.HasPrefix(path, "$.") {
		return ""
	}
	body, err := g.cap.store.Bodies(request.Device, request.ID, trafficBodyMax)
	if err != nil || body.ResponseCut || body.ResponseEncoding != "" {
		return ""
	}
	redacted, binary := traffic.RedactBody("application/json", body.Response)
	if binary {
		return ""
	}
	value, err := teststudio.ExtractJSONPath([]byte(redacted), path)
	if err != nil {
		return ""
	}
	switch scalar := value.(type) {
	case string:
		if scalar != traffic.Redacted {
			return reportText(scalar, 300)
		}
	case bool, float64:
		return fmt.Sprint(scalar)
	}
	return ""
}
