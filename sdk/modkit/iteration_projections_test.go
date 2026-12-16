package modkit

import (
	"fmt"
	"strings"
	"testing"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestIterationProjectionClient(t *testing.T) {
	t.Parallel()
	const image = `{"id":"i","agent":"a","image_ref":"ref","image_version":"","image_digest":"d"}`
	const usage = `{"iteration":"i","agent":"a","task_key":"","started_at":"s","input_tokens":9007199254740993,"output_tokens":0,"cache_write_tokens":0,"cache_read_tokens":0,"cost_usd":0.0000000001,"image_ref":"ref","image_version":"","image_digest":"d"}`
	client := func(path, result string) *Client {
		return readClient(t, path, readReply(200, fmt.Sprintf(`{"ok":true,"result":%s}`, result)))
	}
	images := func(result string) (modproto.IterationImagesResponse, error) {
		return client("iterations/images", result).IterationImages(t.Context(), modproto.IterationImagesRequest{IDs: []string{"i"}})
	}
	byIteration := func(result string, versions bool) (modproto.AIUsageByIterationResponse, error) {
		return client("ai/usage/by-iteration", result).AIUsageByIteration(t.Context(), modproto.AIUsageByIterationRequest{TaskKeys: []string{"T"}, IncludeFallbackVersions: versions})
	}
	img, err := images(`{"rows":[` + image + `]}`)
	if err != nil || len(img.Rows) != 1 || img.Rows[0].ID != "i" || img.Rows[0].ImageVersion != "" || img.Rows[0].ImageDigest != "d" {
		t.Fatalf("image=%+v err=%v", img, err)
	}
	got, err := byIteration(`{"rows":[`+usage+`],"fallback_versions":{"d":"v"}}`, true)
	if err != nil || len(got.Rows) != 1 || got.Rows[0].InputTokens != 9007199254740993 || got.Rows[0].CostUSD != 1e-10 || got.FallbackVersions["d"] != "v" {
		t.Fatalf("usage=%+v err=%v", got, err)
	}
	if got, err := byIteration(`{"rows":[],"fallback_versions":{}}`, true); err != nil || got.Rows == nil || got.FallbackVersions == nil {
		t.Fatalf("empty usage=%+v err=%v", got, err)
	}
	if got, err := byIteration(`{"rows":[]}`, false); err != nil || got.Rows == nil {
		t.Fatalf("unrequested fallback=%+v err=%v", got, err)
	}
	for _, bad := range []string{
		`{}`, `{"rows":null}`, `{"rows":[null]}`, `{"rows":[` + image + `,{}]}`,
		`{"rows":[` + image + `],"rows":[]}`, `{"ROWS":[]}`,
		`{"rows":[` + strings.Replace(image, `"image_version":"",`, "", 1) + `]}`,
		`{"rows":[` + strings.Replace(image, `"d"`, "null", 1) + `]}`,
	} {
		if got, err := images(bad); err == nil || got.Rows != nil {
			t.Errorf("invalid images %s yielded %+v, %v", bad, got, err)
		}
	}
	for _, bad := range []string{
		`{}`, `{"rows":null}`, `{"rows":[null]}`, `{"rows":[` + usage + `,{}]}`,
		`{"rows":[` + usage + `],"rows":[]}`, `{"ROWS":[]}`,
		`{"rows":[` + strings.Replace(usage, `"cache_read_tokens":0,`, "", 1) + `]}`,
		`{"rows":[` + strings.Replace(usage, `"task_key":""`, `"task_key":null`, 1) + `]}`,
	} {
		if got, err := byIteration(bad, false); err == nil || got.Rows != nil {
			t.Errorf("invalid usage %s yielded %+v, %v", bad, got, err)
		}
	}
	for _, bad := range []string{
		`{"rows":[]}`, `{"rows":[],"fallback_versions":null}`, `{"rows":[],"fallback_versions":{"d":null}}`,
		`{"rows":[],"fallback_versions":{"d":"v"},"fallback_versions":{}}`, `{"rows":[],"FALLBACK_VERSIONS":{}}`,
	} {
		if got, err := byIteration(bad, true); err == nil || got.Rows != nil {
			t.Errorf("invalid fallback %s yielded %+v, %v", bad, got, err)
		}
	}
}
