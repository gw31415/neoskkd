# neoskkd

**文脈で候補を並べ替える SKK 辞書サーバー。**

![goda-skk.vim だけを入れた Neovim で、同じ読みの「こうえん」「きかい」「きく」を文脈どおりに変換するところ](docs/demo/demo.gif)

<sub>学習していないまっさらな状態で、どの変換も 1 番目の候補をそのまま確定しています (SKK-JISYO.L、shuntelligence S9)。録画の手順は [docs/demo](docs/demo/demo.tape)。</sub>

「教授の こうえん」なら講演、「薬が きく」なら効く。カーソルの前の文を変換モデルに読ませて、SKK 辞書の候補を並べ替えます。候補はあくまで SKK 辞書とユーザー辞書の語だけで、文章を生成することはありません。

```
goda-skk.vim ── Unix ソケット ──▶ neoskkd ─┬─ SKK 辞書 (myhugejisyo、SKK-JISYO.L …)
                                           ├─ ユーザー辞書 (確定・削除の操作の記録)
                                           └─ 変換モデル (shuntelligence / zenz)
```

## Features

- [x] 文脈で候補を選ぶ: カーソルの前の文だけで候補を並べ替える
- [x] 変換モデルを選べる: [shuntelligence](https://github.com/shuntilettuce/Japanese-IME-for-HarmonyOS-next) (既定、CPU で数ミリ秒) と [zenz](https://huggingface.co/Miwa-Keita) (llama.cpp)
- [x] 送りありの変換: 打った送り仮名まで含めて評価する (「薬が きく」→ 効く)
- [x] 学習した語を無条件に先頭にしない: 確定の回数と新しさを点数に足し、文脈と同じ土俵で比べる
- [x] 学習は使った量で薄れる: 時間ではなく「その後にほかの語を何回確定したか」で半減する
- [x] 補完: 読みの前方一致で見出しと候補を返す
- [x] 大きな辞書を速く読む: mmap とハッシュ索引で 228 万見出しを 0.5 秒
- [x] goda-skk.vim のクライアント (`neoskkdict`)
- [x] ユーザー辞書を操作の記録 (CRDT) として持つ: 端末ごとの操作をどの順で混ぜても同じ辞書になる
- [x] ユーザー辞書の CRDT 同期: 端末どうしが tailnet の中で操作をすぐ送り合い (つなぎっぱなしのストリーム、ポーリングなし)、同じ辞書に収束する (`--sync-listen` / `--sync-peer`、[docs/sync.md](docs/sync.md))

## クライアント

neoskkd は SKK の入力メソッドから Unix ソケットで引かれます (プロトコルは [EGDP](docs/protocol.md))。今つながるのは次の 2 つです。

| クライアント | 環境 | 中身 |
| --- | --- | --- |
| [goda-skk.vim](https://github.com/Shougo/goda-skk.vim) | Vim / Neovim | Shougo さんの、Go で書いて Go で設定する SKK (skkeleton の後継)。設定モジュールで `neoskkdict` を辞書にする ([下](#goda-skkvim-から使う)) |
| [amacSKK](https://github.com/gw31415/amacSKK) | macOS | [macSKK](https://github.com/mtgto/macSKK) (mtgto さんの macOS 用 SKK) のフォーク。ユーザー辞書を neoskkd に任せ、変換・補完・単語登録・削除を EGDP で送る。`brew install gw31415/tap/amacskk` |

本家の macSKK は neoskkd を引きません (EGDP を話すのは amacSKK だけ)。amacSKK は本家の最新リリースに差分を 1 コミット載せて追いかけています。

## 候補の点数

読み $y$ の候補 $c$ ごとに、まず文脈を使わない事前の点数を付けます。

$$
\mathrm{prior}(c) = w_{\mathrm{user}} \log\left(1 + n_c\right) \cdot 2^{-s_c / H} - w_{\mathrm{rank}} \log\left(1 + r_c\right)
$$

文脈 $x$ (カーソルの前の今の文) があるときは、事前の点数の上位 $K$ 個を次の式で並べ直します。前文の末尾 2〜8 文字と候補をつなぐと辞書の語になり、見出しの末尾も今回の読みと一致すれば $B=5$、それ以外は $B=0$ です。送り仮名は実際に入力した分を含めます。たとえば「左右」に続く「たいしょう」では「左右対称」の項目が「対称」の加点に使われます。

$$
\mathrm{score}(c \mid x) = \mathrm{lm}(c \mid x, y) + \tfrac{1}{2}\mathrm{prior}(c) + B
$$

1 位と 2 位の差が $m$ 以上なら、1 位に自信がある (`sure`) と答えます。

$$
\mathrm{score}(c_1 \mid x) - \mathrm{score}(c_2 \mid x) \ge m
$$

| 記号 | 意味 | 既定 (オプション) |
| --- | --- | --- |
| $r_c$ | SKK 辞書の中の順位 (0 始まり)。ユーザー辞書にしか無い語は 0 | |
| $n_c$ | 確定した回数 (全端末の合計、最後の削除より後) | |
| $s_c$ | 最後に確定してから、ほかの語も含めて確定した回数 | |
| $w_{\mathrm{rank}}$ | 辞書の順位の重み | 1.0 (`--w-rank`) |
| $w_{\mathrm{user}}$ | 確定の重み | 1.6 (`--w-user`) |
| $H$ | 確定の加点が半分になる回数 | 1000 (`--half-life`) |
| $K$ | モデルで点数を付ける候補の数 | 12 (`--top-k`) |
| $m$ | `sure` の差 | 2.0 (`--margin`) |

$\mathrm{lm}$ はモデルごとに次のとおりです。

- **shuntelligence:** 文脈付きで読みを変換した上位 40 経路のうち、候補と同じ表記の経路のコストを $-1/1000$ 倍したもの (`--scale`)。経路に無い候補は、いちばん悪い経路より 2 低い。
- **zenz:** 候補の対数確率。

`--refine` を指定すると、shuntelligence の採点後に首位との差が 6 点未満の通常候補が複数あるとき、Zenz でも比較します。Zenz に渡すのは前文・読み・各候補の表記です。候補の末尾までの対数確率が比較対象の最大値から $d$ だけ低ければ、上の点数から $\min(6, 1.5d)$ を引きます。したがって、6 点以上離れた候補が逆転することはありません。両モデルは同じ時間制限を共有し、再採点が間に合わないときは最初の採点を使います。

たとえば 1 回確定した直後の語は $1.6 \log 2 \approx 1.11$ の加点です。文脈が無ければ辞書の 3 番目までの語は先頭に上がりますが、文脈があってモデルが別の語を強く推すときはモデルが勝ちます。

## はじめかた

C++17 のコンパイラと Go 1.26 以降が要ります。

```sh
git clone https://github.com/gw31415/neoskkd && cd neoskkd
make            # bin/neoskkd
make models     # ~/.local/share/neoskkd に shuntelligence のモデルと辞書 (SHA-256 を確かめる)

bin/neoskkd --model ~/.local/share/neoskkd/shuntelligence-open-S9.bin \
  --dict ~/.skk/SKK-JISYO.myhugejisyo.utf8
```

別の端末で引いてみます。

```sh
bin/neoskkd lookup --before 教授の こうえん
bin/neoskkd lookup --before 薬が --okuri く きk
```

<details>
<summary>zenz を使うとき</summary>

```sh
git submodule update --init && make llama && make zenz   # llama.cpp b13005 を静的リンク
ZENZ=refine make models
bin/neoskkd --model ~/.local/share/neoskkd/shuntelligence-open-S9.bin \
  --refine ~/.local/share/neoskkd/zenz-v3.2-small-Q5_K_M.gguf --dict ...
# zenz 単独で使うとき
ZENZ=1 make models
bin/neoskkd --backend zenz --model ~/.local/share/neoskkd/sweet-zenz-v1.2-small-Q8_0.gguf --dict ...
```

</details>

### おもなオプション

| オプション | 内容 |
| --- | --- |
| `--dict PATH` | SKK 辞書 (くり返せる。前のものが優先) |
| `--model PATH` | モデル。shuntelligence は同じフォルダの `kkc_lex_clean.bin` も使う |
| `--refine PATH` | shunti の上位候補を [Zenz v3.2 Small](https://huggingface.co/Miwa-Keita/zenz-v3.2-small-gguf) (CC BY-SA 4.0) で再採点。llama ビルド用 |
| `--backend shunti\|zenz` | モデルの種類 (既定 `shunti`) |
| `--socket PATH` | ソケット (既定 `$XDG_RUNTIME_DIR/neoskkd.sock`) |
| `--state DIR` | ユーザー辞書の記録の置き場所 (既定 `~/.local/state/neoskkd`) |
| `--take-user-dict CLIENT=PATH` | goda-skk のユーザー辞書のファイルを取り込む (下を参照) |
| `--sync-listen ADDR` | ユーザー辞書の同期を tailnet のアドレスで受ける (`100.x.y.z:1179`、[docs/sync.md](docs/sync.md)) |
| `--sync-peer URL` | 同期を受けている neoskkd とユーザー辞書を同期する (`http://host:1179`、くり返せる)。変わったらすぐ届く |
| `-v` | 引くたびにログを出す (入力中の文の末尾が出る) |

## goda-skk.vim から使う

goda-skk の設定モジュールで、neoskkd を唯一の辞書にします。

```go
import "github.com/gw31415/neoskkd/neoskkdict"

nd := neoskkdict.New(neoskkdict.Params{})
p, err := engine.New(engine.Config{
	Dictionaries:   []engine.Dictionary{engine.Prefer(nd)},
	UserDictionary: "/run/user/1000/goda-skk/user-jisyo.utf8", // --take-user-dict と同じファイル
	Keymaps:        map[string]map[string]string{"henkan": {"X": "purgeCandidate"}},
})
if err != nil {
	log.Fatal(err)
}
host.Main(neoskkdict.WithPurge(p, nd)) // engine.Main の代わり
```

```sh
neoskkd ... --take-user-dict goda=/run/user/1000/goda-skk/user-jisyo.utf8
```

goda-skk.vim は確定を辞書に知らせる口を持たないので、次の 2 つで補います。

| 仕組み | すること |
| --- | --- |
| `--take-user-dict` | goda が書くユーザー辞書のファイルを neoskkd が取り込み、すぐ空にする。goda は自分で何も先頭に置かなくなる。受け渡しだけのファイルなので tmpfs などに置くとよい |
| `neoskkdict.WithPurge` | `X` の削除の確認に Yes と答えたとき、neoskkd にも削除を送る |

neoskkd が答えないとき (300ms) は候補なしになり、入力は待たされません。

## ベンチマーク

`bench` はサーバーと同じく前文だけを使います。以下は変更前の参考値です。

27 の例文で、文脈から正しい候補を先頭に出せたかを数えます (`testdata/cases.tsv`、SKK-JISYO.L、x86 4 コア)。

| モデル | サイズ | 正解 | sure (うち正解) | 中央値 | 最大 |
| --- | --- | --- | --- | --- | --- |
| 辞書の順のまま | | 11/27 | | | |
| shuntelligence S9 (既定) | 8.3 MB | **21/27** | 15 (13) | **4 ms** | 31 ms |
| shuntelligence M5 | 19.7 MB | 21/27 | 14 (14) | 8 ms | 52 ms |
| shuntelligence XS6 | 2.7 MB | 16/27 | 8 (7) | 3 ms | 26 ms |
| shuntelligence PureXS2 | 2.7 MB | 15/27 | 8 (8) | 1 ms | 25 ms |
| sweet-zenz v1.2 small Q8_0 | | 21/27 | 13 (13) | 22 ms | 71 ms |

```sh
bin/neoskkd bench --model ~/.local/share/neoskkd/shuntelligence-open-S9.bin --dict SKK-JISYO.L --repeat 3
```

## 開発

```sh
go test ./...   # モデル無しで動くもの
NEOSKKD_SHUNTI=~/.local/share/neoskkd NEOSKKD_JISYO_L=SKK-JISYO.L go test ./neoskkdict   # goda-skk から実際の neoskkd を引く
```

| パス | 中身 |
| --- | --- |
| `cmd/neoskkd` | サーバーと `lookup`・`bench` |
| `protocol` | 通信の型 ([docs/protocol.md](docs/protocol.md)) |
| `neoskkdict` | goda-skk.vim のクライアント |
| `internal/rank` | 候補の点数 |
| `internal/userdict` | ユーザー辞書 (操作の記録) |
| `internal/jisyo` | SKK 辞書の読み込み |
| `internal/shunti`・`internal/zenz` | 変換モデル |
| `internal/server` | ソケットのサーバー |

## ライセンス

neoskkd は [Apache License 2.0](LICENSE) です。

同梱の [shuntelligence のエンジン](third_party/shuntelligence) と [llama.cpp](https://github.com/ggml-org/llama.cpp) は MIT です。モデルと辞書はリポジトリに含めず、`make models` で取ります (shuntelligence のモデルは MIT、変換用の辞書は MIT と Mozc の BSD-3-Clause / IPAdic)。
