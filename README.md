# neoskkd

SKK の変換候補を、カーソルの前の文脈に合わせて並べ替える辞書サーバー (試作)。候補は SKK 辞書 (myhugejisyo など) とユーザー辞書の語だけで、文章は生成しない。goda-skk.vim からは `neoskkdict` パッケージで使う。

```
goda-skk ──neoskkdict──Unix ソケット (JSON 行)──▶ neoskkd ─┬─ SKK 辞書 (mmap、ハッシュ索引)
                                                          ├─ ユーザー辞書 (確定の記録。goda のファイルは取り込んで空にする)
                                                          └─ モデル: shuntelligence (既定) か zenz (llama.cpp)
```

- 通信仕様: Extended goda-skk Dictionary Protocol (EGDP)、[docs/protocol.md](docs/protocol.md)
- ユーザー辞書: [docs/userdict.md](docs/userdict.md)
- モデル
  - **shuntelligence** (既定): shunti IME の変換エンジン。エンジン (C++17、標準ライブラリだけ、MIT) を `third_party/shuntelligence` に同梱して cgo で一緒にビルドする。モデルとクリーン辞書は [shuntelligence Open v1](https://github.com/shuntilettuce/Japanese-IME-for-HarmonyOS-next/releases/tag/shuntelligence-open-v1) から取る (モデル MIT、辞書 MIT + Mozc の BSD-3-Clause / IPAdic)。
  - **zenz** (任意): `-tags llama` を付けてビルドしたときだけ入る。llama.cpp (`third_party/llama.cpp`、b13005 に固定) を静的リンクする。

## ビルドと起動

```sh
make                 # bin/neoskkd (shuntelligence)
make models          # ~/.local/share/neoskkd にモデルと辞書 (SHA-256 を確かめる)
bin/neoskkd --model ~/.local/share/neoskkd/shuntelligence-open-S9.bin \
  --dict ~/.skk/SKK-JISYO.myhugejisyo.utf8 --take-user-dict goda=~/.skk/user-jisyo.utf8
bin/neoskkd lookup --before 教授の こうえん   # 試す

# zenz も使うとき
git submodule update --init && make llama && make zenz
ZENZ=1 make models
bin/neoskkd --backend zenz --model ~/.local/share/neoskkd/sweet-zenz-v1.2-small-Q8_0.gguf --dict ...
```

shuntelligence は `--model` と同じフォルダの `kkc_lex_clean.bin`・`kkc_variants_clean.tsv` を使う (`--lex`・`--variants` で変えられる)。主なオプション: `--top-k` (12)、`--w-rank` (1.0)、`--margin` (2.0)、`--scale` (shuntelligence のコストを点数 1 にする量、1000)、`--socket`、`-v` (lookup ごとにログ。入力中の文が出る)。

## goda-skk から使う

```go
import "github.com/gw31415/neoskkd/neoskkdict"

nd := neoskkdict.New(neoskkdict.Params{}) // ソケットは既定の場所。補完もこれ
p, err := engine.New(engine.Config{
	Dictionaries:   []engine.Dictionary{engine.Prefer(nd)},
	UserDictionary: "~/.skk/user-jisyo.utf8", // neoskkd の --take-user-dict goda=... と同じファイル
	Keymaps: map[string]map[string]string{"henkan": {"X": "purgeCandidate"}},
})
...
host.Main(neoskkdict.WithPurge(p, nd)) // engine.Main の代わり。X の削除を neoskkd にも届ける
```

- ユーザー辞書は neoskkd だけが持つ。ほかの IME は `learn`・`register`・`purge` を送る (EGDP、docs/protocol.md)。goda-skk.vim はそれを送れないので、neoskkd を `--take-user-dict goda=PATH` (オプトイン) で起動する。goda が学習してファイルに書くと、neoskkd がすぐ確定として記録し、ファイルを空の辞書に差し替える。goda は変換のたびにファイルを読み直すので、自分では何も先頭に置かず、neoskkd の並びがそのまま出る。
- 学習した語は無条件に先頭にはならない。確定の回数と新しさの加点がモデルの点数・辞書順と同じ式で比べられる (docs/protocol.md の「候補の並び」)。
- goda の `X` (候補の削除) はファイルに出てこない (goda は自分の辞書にある語しか消さない)。`neoskkdict.WithPurge` で包むと、削除の確認 ("Really purge? ...") に Yes と答えたときに neoskkd に `purge` を送る。使わない語は、ほかの語を確定するにつれて加点が薄れていく (既定 3000 回で半分)。
- `engine.NoLearn` は付けない (返すのは辞書の語なので、確定したら学習されてよい)。
- 300ms 以内に答えない・つながらないときは候補なしになる (つながらないときは 5 秒ごとにしか試さない)。ほかに辞書が無いと、ユーザー辞書に無い読みは単語登録になるので、neoskkd は常駐させておく。

## 例文ベンチ

`testdata/cases.tsv` (試作 zenzserv の 27 例文。行を足して増やせる) を流す:

```sh
bin/neoskkd bench --model ~/.local/share/neoskkd/shuntelligence-open-S9.bin --dict SKK-JISYO.L --repeat 3
```

SKK-JISYO.L、クラウドの x86 CPU 4 コアで測った値 (2026-12-05):

| モデル | 正解 | sure (うち正解) | 中央値 | 最大 |
| --- | --- | --- | --- | --- |
| 辞書の順のまま | 11/27 | | | |
| shuntelligence S9 (8.3MB) | 21/27 | 15 (13) | 4ms | 31ms |
| shuntelligence M5 (19.7MB) | 21/27 | 14 (14) | 8ms | 52ms |
| shuntelligence XS6 (2.7MB) | 16/27 | 8 (7) | 3ms | 26ms |
| shuntelligence PureXS2 (2.7MB) | 15/27 | 8 (8) | 1ms | 25ms |
| sweet-zenz v1.2 small Q8_0 | 21/27 | 13 (13) | 22ms | 71ms |

sure の閾値 (`--margin`、`--scale`) は 27 例文で仮に決めた値で、実際の記録 (M4) を見て決め直す。

## テスト

```sh
go test ./...                                   # モデル無しで動くもの
NEOSKKD_SHUNTI=<Open v1 のファイルのフォルダ> NEOSKKD_JISYO_L=SKK-JISYO.L go test ./neoskkdict  # goda の engine から実際の neoskkd を引く
NEOSKKD_MODEL=sweet-zenz.gguf go test -tags llama ./internal/zenz  # 試作 (llama-cpp-python 0.3.38) と対数確率が合うか
NEOSKKD_HUGE=myhugejisyo go test -run Huge -v ./internal/jisyo     # 大きな辞書の読み込み時間
```

`testdata/logprobs.json` は `scripts/reference_logprobs.py` で試作 zenzserv から作った。

## 構成

| パス | 中身 |
| --- | --- |
| `cmd/neoskkd` | サーバー・`bench`・`lookup` |
| `protocol` | 通信の型 (cgo なし、クライアント用) |
| `neoskkdict` | goda-skk.vim の辞書 (`OkuriDictionary`・`SureDictionary`) |
| `internal/jisyo` | SKK-JISYO の読み込みと内部表現 (読みと送り・語と注釈・送り仮名ブロック・数値と Lisp を分けて持つ) |
| `internal/userdict` | ユーザー辞書を確定・削除の操作の記録 (CRDT) として持つ。goda のファイルを取り込んで空にする |
| `internal/rank` | 候補の並べ方 (事前の点数・モデル) と sure |
| `internal/shunti` | shuntelligence のエンジンを呼ぶ |
| `internal/zenz` | llama.cpp で zenz を呼ぶ (`-tags llama`) |
| `internal/server` | Unix ソケットのサーバー |

## ライセンス

`third_party/shuntelligence` は MIT (shuntilettuce)、`third_party/llama.cpp` は MIT。モデルと辞書はリポジトリに含めない。
