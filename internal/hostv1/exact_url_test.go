package hostv1_test

import (
	"strings"
	"testing"

	"github.com/tako0614/terraform-provider-takoform/internal/hostv1"
)

func TestValidateExactURL(t *testing.T) {
	for _, raw := range []string{
		"https://forms.example/v1/Widget/", "https://meters.example/v1/byte-hours",
		"https://forms.example:8443/contracts/example@v1", "https://forms.example/",
		"https://forms.example/items/%E6%97%A5", "https://forms.example/items/file%2ename",
		"https://forms.example/" + strings.Repeat("a", 2048-len("https://forms.example/")),
	} {
		if err := hostv1.ValidateExactURL(raw, false); err != nil {
			t.Errorf("%s: %v", raw, err)
		}
	}
	for _, raw := range []string{
		"", "https://forms.example", "https://forms.example//form", "https://forms.example/form//",
		"https://forms.example/./form", "https://forms.example/../form", "https://forms.example/%2e/form",
		"https://forms.example/.%2E/form", "https://forms.example/%2E%2e", "https://forms.example/form?",
		"https://forms.example/form#", "https://forms.example/form?q=1", "https://forms.example:443/form",
		"https://forms.example:0443/form", "https://forms.example:65536/form", "https://forms.example:/form",
		"https://forms.example:0/form", "https://forms.example:08443/form",
		"https://alice@forms.example/form", "https://alice:pwd@forms.example/form",
		"https://127.0.0.1/form", "https://[::1]/form", "https://2130706433/form",
		"https://0x7f000001/form", "https://0x7f.0.0.0x1/form", "https://127.1/form",
		"https://Forms.example/form", "https://forms.example./form", "HTTPS://forms.example/form",
		"https://fo_rms.example/form", "https://forms.example/日本語", "https://fórms.example/form",
		"https://forms.example/%FF", "https://forms.example/%AB%E0", "https://forms.example/%", "https://forms.example/[]",
		"https://forms.example/a\\b", "https://" + strings.Repeat("a", 64) + ".example/form",
		"https://forms.example/" + strings.Repeat("a", 2049-len("https://forms.example/")),
		"http://forms.example/form", "http://127.0.0.1:8080/form", "http://[::1]:8080/form",
	} {
		if err := hostv1.ValidateExactURL(raw, false); err == nil {
			t.Errorf("accepted invalid ExactUrl %.80q", raw)
		}
	}
	for _, raw := range []string{"http://localhost/api", "http://localhost:8080/api", "http://127.0.0.1/api",
		"http://127.0.0.1:8080/api", "http://[::1]/api", "http://[::1]:8080/api"} {
		if err := hostv1.ValidateExactURL(raw, true); err != nil {
			t.Errorf("%s: %v", raw, err)
		}
	}
	for _, raw := range []string{
		"http://127.0.0.2:8080/api",
		"http://[::ffff:127.0.0.1]:8080/api",
		"http://127.0.0.1:80/api",
		"http://localhost:80/api",
		"http://[::1]:80/api",
		"http://127.0.0.1:0/api",
		"http://127.0.0.1:08080/api",
	} {
		if err := hostv1.ValidateExactURL(raw, true); err == nil {
			t.Errorf("accepted %s as an opted-in loopback address", raw)
		}
	}
}
