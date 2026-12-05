package shunti

import (
	"os"
	"path/filepath"
	"testing"
)

// NEOSKKD_SHUNTI: the folder with kkc_lex_clean.bin,
// shuntelligence-open-S9.bin and kkc_variants_clean.tsv (the release
// shuntelligence-open-v1).
func open(t testing.TB) *Engine {
	dir := os.Getenv("NEOSKKD_SHUNTI")
	if dir == "" {
		t.Skip("NEOSKKD_SHUNTI is not set")
	}
	model := os.Getenv("NEOSKKD_SHUNTI_MODEL")
	if model == "" {
		model = "shuntelligence-open-S9.bin"
	}
	e, err := Open(Params{
		Lex: filepath.Join(dir, "kkc_lex_clean.bin"), Model: filepath.Join(dir, model),
		Variants: filepath.Join(dir, "kkc_variants_clean.tsv"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close)
	return e
}

func TestConvert(t *testing.T) {
	e := open(t)
	for _, tc := range []struct{ left, kana, want string }{
		{"教授の", "こうえん", "講演"},
		{"薬が", "きく", "効く"},
		{"またとない", "きかい", "機会"},
	} {
		paths, err := e.Convert(tc.left, tc.kana, "", 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(paths) == 0 || paths[0].Text != tc.want {
			t.Errorf("%s|%s: %v", tc.left, tc.kana, paths)
		}
		t.Logf("%s|%s: %v", tc.left, tc.kana, paths[:min(5, len(paths))])
	}
}
