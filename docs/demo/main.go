// neoskkd のデモ用の goda-skk の設定: 辞書は neoskkd だけ。
package main

import (
	"log"

	"github.com/Shougo/goda-skk.vim/engine"
	"github.com/Shougo/goda.vim/host"
	"github.com/gw31415/neoskkd/neoskkdict"
)

func main() {
	nd := neoskkdict.New(neoskkdict.Params{Socket: "/home/user/demo-data/state/neoskkd.sock"})
	p, err := engine.New(engine.Config{
		Dictionaries:   []engine.Dictionary{engine.Prefer(nd)},
		UserDictionary: "/home/user/demo-data/handoff/user-jisyo.utf8",
		OrderFile:      "/home/user/demo-data/handoff/order",
		// ▽▼ は曖昧幅で隣の文字に重なるので、dotfiles と同じ半角の三角にする
		MarkerHenkan:       new("▹"),
		MarkerHenkanSelect: new("▸"),
	})
	if err != nil {
		log.Fatal(err)
	}
	host.Main(neoskkdict.WithPurge(p, nd))
}
