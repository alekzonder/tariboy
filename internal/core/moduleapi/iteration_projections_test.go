package moduleapi

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

type projectionWriter struct {
	*environmentWriter
	beforeWrite func()
}

func (w projectionWriter) Write(data []byte) (int, error) {
	w.beforeWrite()
	return w.ResponseRecorder.Write(data)
}

func TestIterationProjections(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	_, err := st.DB.Exec(`INSERT INTO iterations(id, agent, trigger, status, started_at, image_ref, image_version, image_digest)
		VALUES ('one','alice','manual','done','2026-01-01T00:00:00.000000000Z','dev:edge','1','abc');
		INSERT INTO ai_requests(id, ts, agent, iteration, task_id, status, input_tokens, cost_usd)
		VALUES ('req','2026-01-01T00:00:00.000000000Z','alice','one',' X ','ok',9007199254740993,0.000000001)`)
	if err != nil {
		t.Fatal(err)
	}
	reg := modulehost.NewTokenRegistry(nil)
	tok := readToken(t, reg, "iterations.images", "ai.usage")
	a := New(Config{Tokens: reg, Reader: st.Reader(), Log: quiet()})
	read := func(path, body string, out any) {
		t.Helper()
		response := &environmentWriter{ResponseRecorder: httptest.NewRecorder()}
		w := projectionWriter{response, func() {
			if response.write.IsZero() {
				t.Error("missing response deadline")
			}
			if n := st.Reader().Stats().InUse; n != 0 {
				t.Errorf("held %d readers during response", n)
			}
		}}
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("X-Module-Token", tok)
		a.ServeHTTP(w, req)
		if w.Code != 200 || modproto.DecodeServiceResult(w.Body.Bytes(), out) != nil {
			t.Fatalf("got %d %s", w.Code, w.Body)
		}
	}
	var images modproto.IterationImagesResponse
	read(imagesPath, `{"ids":["missing","one"]}`, &images)
	if len(images.Rows) != 1 || images.Rows[0].ID != "one" || images.Rows[0].ImageVersion != "1" {
		t.Fatalf("images: %+v", images)
	}
	const period = `"since":"2026-01-01T00:00:00.000000000Z","until":"2026-01-01T00:00:00.000000001Z"`
	for _, selector := range []string{period, `"task_keys":[" X "]`} {
		var usage modproto.AIUsageByIterationResponse
		read(usagePath, `{`+selector+`,"include_fallback_versions":true}`, &usage)
		if len(usage.Rows) != 1 || usage.Rows[0].InputTokens != 9007199254740993 || usage.Rows[0].CostUSD != 1e-9 || usage.FallbackVersions["abc"] != "1" {
			t.Fatalf("%s: %+v", selector, usage)
		}
	}
	for path, bodies := range map[string][]string{
		imagesPath: {`{}`, `{"ids":[]}`, `{"ids":[""]}`, `{"ids":["one","one"]}`, `{"ids":["one","two","three"]}`},
		usagePath: {`{}`, `{"task_keys":[]}`, `{"task_keys":["X",""]}`, `{"task_keys":["X"],"since":""}`,
			`{"task_keys":[],` + period + `}`, `{"task_keys":["X"],` + period + `}`,
			`{"since":"2026-01-01T00:00:00.000000000Z"}`, `{"until":"2026-01-01T00:00:00.000000000Z"}`,
			`{` + strings.Replace(period, ".000000001Z", "Z", 1) + `}`, `{` + strings.Replace(period, ".000000001Z", ".000000000Z", 1) + `}`,
			`{` + strings.Replace(period, ".000000000Z", ".000000002Z", 1) + `}`},
	} {
		for _, bad := range bodies {
			if rr := call(a, "POST", path, tok, bad); rr.Code != 400 {
				t.Errorf("invalid selector %s: got %d %s", bad, rr.Code, rr.Body)
			}
		}
	}
}
