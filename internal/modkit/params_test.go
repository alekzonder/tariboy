package modkit

import (
	"reflect"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/sdk/modkit"
)

func TestParamsMatchRegistryParams(t *testing.T) {
	t.Parallel()
	values := []any{float64(3), 3, int64(3), "3", " 3 ", 3.5, true, "a, b,,c", []any{"a", " b ", 1},
		[]string{"x", " "}, nil, map[string]any{}, map[string]any{"k": "v"}, "", float64(1e300)}
	for _, v := range values {
		mp := modkit.Params{"k": v}
		rp := registry.Params{"k": v}
		for _, key := range []string{"k", "absent"} {
			if got, want := mp.String(key), rp.String(key); got != want {
				t.Errorf("String(%v) = %q, want %q", v, got, want)
			}
			if got, want := mp.Trimmed(key), rp.Trimmed(key); got != want {
				t.Errorf("Trimmed(%v) = %q, want %q", v, got, want)
			}
			if got, want := mp.OptString(key), rp.OptString(key); !reflect.DeepEqual(got, want) {
				t.Errorf("OptString(%v) = %v, want %v", v, got, want)
			}
			if got, want := mp.Int64(key), rp.Int64(key); got != want {
				t.Errorf("Int64(%v) = %d, want %d", v, got, want)
			}
			if got, want := mp.Strings(key), rp.Strings(key); !reflect.DeepEqual(got, want) {
				t.Errorf("Strings(%v) = %#v, want %#v", v, got, want)
			}
			if got, want := mp.Has(key), rp.Has(key); got != want {
				t.Errorf("Has(%v) = %v, want %v", v, got, want)
			}
			var gotOut, wantOut any
			gotErr, wantErr := mp.Decode(key, &gotOut), rp.Decode(key, &wantOut)
			if (gotErr == nil) != (wantErr == nil) || !reflect.DeepEqual(gotOut, wantOut) {
				t.Errorf("Decode(%v) = %v %v, want %v %v", v, gotOut, gotErr, wantOut, wantErr)
			}
		}
	}
}
