package runnerapi

import (
	"strings"
	"testing"
)

func TestCheckPreviewURL(t *testing.T) {
	for tmpl, ok := range map[string]bool{
		"https://{host}.preview.example.com":                       true,
		"http://{host}.localhost:8080":                             true,
		"https://{host}.p.example.com/":                            true,
		"https://preview.example.com/{host}":                       false, // the proxy routes by the first label only
		"https://app.{host}.example.com":                           false,
		"https://{host}.p.example.com/{host}":                      false,
		"https://{host}":                                           false,
		"https://{host}x.p.example.com":                            false,
		"ftp://{host}.p.example.com":                               false,
		"https://u@{host}.p.example.com":                           false,
		"https://{host}.p.example.com?a=1":                         false,
		"https://{host}.p.example.com#f":                           false,
		"https://p.example.com":                                    false,
		"https://{host}.p.example.com/" + strings.Repeat("a", 500): false,
	} {
		if err := CheckPreviewURL(tmpl); (err == nil) != ok {
			t.Errorf("CheckPreviewURL(%q) = %v, want ok=%v", tmpl, err, ok)
		}
	}
}
