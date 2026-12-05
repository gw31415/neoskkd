package neoskkdict

import (
	"context"
	"log"
	"strings"

	"github.com/Shougo/goda-skk.vim/engine"
	"github.com/Shougo/goda.vim/sdk"
)

// WithPurge is the plugin p whose purge of a candidate (the function
// purgeCandidate, "X" by default) reaches the server too: goda-skk.vim
// removes a candidate from its own user dictionary only, and does not tell
// the dictionaries, so the candidates learned in neoskkd stayed. Use it in
// place of engine.Main:
//
//	p, err := engine.New(cfg)
//	...
//	host.Main(neoskkdict.WithPurge(p, nd))
//
// goda-skk.vim has no functions of its own for Keymaps, so the purge is
// taken where it asks the user ("Really purge? WORD /CANDIDATE/"): when the
// answer is yes, the server is told before goda purges.
func WithPurge(p *engine.Plugin, d *Dictionary) sdk.Plugin {
	return purging{p, d}
}

type purging struct {
	*engine.Plugin
	d *Dictionary
}

func (p purging) Handlers() map[string]sdk.Handler {
	hs := p.Plugin.Handlers()
	if h := hs["handle"]; h != nil {
		hs["handle"] = func(ctx context.Context, host sdk.Host, args []any) (any, error) {
			return h(ctx, purgeHost{host, p.d}, args)
		}
	}
	return hs
}

// purgeHost is the host, with the answer of the question of the purge
// also sent to the server.
type purgeHost struct {
	sdk.Host
	d *Dictionary
}

const purgeQuestion = "Really purge? "

func (h purgeHost) Call(ctx context.Context, fn string, args ...any) (any, error) {
	v, err := h.Host.Call(ctx, fn, args...)
	if fn != "confirm" || err != nil || len(args) == 0 {
		return v, err
	}
	msg, _ := args[0].(string)
	word, cand, ok := parsePurge(msg)
	if !ok || !yes(v) {
		return v, err
	}
	typ := engine.OkuriNasi
	if _, c := splitOkuri(word); c {
		typ = engine.OkuriAri
	}
	if perr := h.d.Purge(ctx, typ, word, cand); perr != nil {
		log.Printf("goda-skk: purge %s /%s/: %v", word, cand, perr)
	}
	return v, err
}

// parsePurge reads "Really purge? こうえん /公演/".
func parsePurge(msg string) (word, cand string, ok bool) {
	rest, ok := strings.CutPrefix(msg, purgeQuestion)
	if !ok {
		return "", "", false
	}
	word, cand, ok = strings.Cut(rest, " /")
	if !ok || !strings.HasSuffix(cand, "/") {
		return "", "", false
	}
	return word, strings.TrimSuffix(cand, "/"), word != "" && cand != "/"
}

func yes(v any) bool {
	switch n := v.(type) {
	case int:
		return n == 1
	case int64:
		return n == 1
	case float64:
		return n == 1
	}
	return false
}

// splitOkuri reports whether word ("おおi") ends with the consonant of an
// okurigana.
func splitOkuri(word string) (string, bool) {
	if len(word) < 2 {
		return word, false
	}
	last := word[len(word)-1]
	if last < 'a' || last > 'z' {
		return word, false
	}
	for _, r := range word[:len(word)-1] {
		if r >= 0x80 {
			return word[:len(word)-1], true
		}
	}
	return word, false
}
