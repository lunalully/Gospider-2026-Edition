package result

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestResultJSONLegacyAndModernKeys(t *testing.T) {
	res := &Result{
		Input:       "https://example.com/",
		Source:      "https://example.com/app.js",
		Type:        TypeLinkFinder,
		Output:      "https://example.com/api/v1/users",
		Method:      MethodJSAPI,
		Verified:    false,
		Depth:       2,
		Domain:      "example.com",
		Timestamp:   "2026-01-02T03:04:05Z",
		RawBody:     "<html>secret raw</html>",
		Redirect:    "https://example.com/next",
		ContentType: "text/html",
		StatusCode:  200,
		Length:      42,
	}
	b, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	s := string(b)
	for _, key := range []string{
		`"input"`, `"source"`, `"type"`, `"output"`, `"status"`, `"length"`,
		`"method"`, `"verified"`, `"content_type"`, `"redirect"`, `"depth"`,
		`"domain"`, `"timestamp"`,
	} {
		if !strings.Contains(s, key) {
			t.Errorf("JSON missing key %s in %s", key, s)
		}
	}
	if strings.Contains(s, "secret raw") || strings.Contains(s, "RawBody") || strings.Contains(s, `"raw"`) {
		t.Errorf("RawBody must not be serialized: %s", s)
	}
}

func TestResultJSONOmitsEmptyOptionalFields(t *testing.T) {
	res := &Result{Input: "i", Source: "s", Type: TypeURL, Output: "o", Method: MethodSeed, Verified: true, Timestamp: "t"}
	b, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	s := string(b)
	for _, key := range []string{`"content_type"`, `"redirect"`, `"error"`} {
		if strings.Contains(s, key) {
			t.Errorf("optional empty key %s should be omitted: %s", key, s)
		}
	}
}

func TestIsVerifiedURL(t *testing.T) {
	cases := []struct {
		name string
		res  *Result
		want bool
	}{
		{"verified url", &Result{Type: TypeURL, Verified: true}, true},
		{"reference", &Result{Type: TypeHref, Verified: false}, false},
		{"verified non-url", &Result{Type: TypeSourceMap, Verified: true}, false},
		{"nil", nil, false},
	}
	for _, tc := range cases {
		if got := tc.res.IsVerifiedURL(); got != tc.want {
			t.Errorf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
}

func TestCSVRowMatchesColumns(t *testing.T) {
	cols := CSVColumns()
	if len(cols) != 14 {
		t.Fatalf("expected 14 columns, got %d", len(cols))
	}
	res := &Result{
		Input: "in", Source: "src", Type: TypeURL, Output: "https://x/",
		StatusCode: 404, Length: 12, Method: MethodSeed, Verified: true,
		ContentType: "text/plain", Redirect: "https://x/y", Depth: 3,
		Domain: "x", Timestamp: "2026-01-02T03:04:05Z",
	}
	row := res.CSVRow()
	if len(row) != len(cols) {
		t.Fatalf("row len %d != cols len %d", len(row), len(cols))
	}
	if row[4] != "404" || row[5] != "12" || row[7] != "true" || row[10] != "3" {
		t.Errorf("unexpected row values: %v", row)
	}
}
