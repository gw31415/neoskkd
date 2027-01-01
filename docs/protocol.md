# Extended goda-skk Dictionary Protocol (EGDP) 版 1

neoskkd が話す通信仕様。goda-skk.vim の辞書のインターフェース (`Dictionary`・`OkuriDictionary`・`ContextDictionary`・`SureDictionary`・補完) をソケット越しに引けるようにし、ユーザー辞書の操作 (確定・登録・削除・同期) を足したもの。goda-skk 以外の IME (フォークした macSKK など) もクライアントになれる。

neoskkd とクライアント (goda-skk 用の `neoskkdict` など) は、Unix ソケットの上で **1 行に 1 つの JSON** を送り合う (改行区切り、UTF-8)。Go の型は `protocol` パッケージにある。

## 接続

- **ソケット:** `$XDG_RUNTIME_DIR/neoskkd.sock`、`XDG_RUNTIME_DIR` が無ければ `~/.local/state/neoskkd/neoskkd.sock` (`protocol.DefaultSocket()`)。neoskkd は `--socket` で変えられる。パーミッションは 0600 で、作ったユーザーだけがつなげる。
- **接続は使い回す。** 1 つの接続の中では問い合わせを届いた順に 1 つずつ処理し、同じ順で応答を返す。応答には問い合わせと同じ `id` が付く。
- 切れたらクライアントがつなぎ直す。応答を待ちきれずに諦めたクライアントは、その接続を閉じる (遅れて届く応答を読まないため)。
- 1 行は 1 MiB まで。空行は読み飛ばす。
- 外には何も送らない。`before` / `after` にはバッファーの任意の文字列が入るので、neoskkd は既定ではログにも出さない (`-v` のときだけ文の末尾 20 字を出す)。

## 問い合わせ

```json
{"id": 7, "op": "lookup", "type": "ari", "word": "きk", "okuri": "く", "before": "薬が", "client": "goda", "n": 20}
```

| フィールド | 型 | 内容 |
| --- | --- | --- |
| `id` | 整数 | 応答に同じ値が付く。クライアントが決める |
| `op` | 文字列 | `"lookup"`、`"complete"`、`"health"`、ユーザー辞書の `"learn"`・`"register"`・`"purge"`・`"user_list"`・`"reverse"`・`"user_ops"`・`"user_apply"` |
| `type` | 文字列 | `"nasi"` (送りなし、既定) か `"ari"` (送りあり) |
| `word` | 文字列 | SKK の見出し。送りありは送り仮名の子音で終わる (`"おおi"`、`"きk"`)。数を含む読みは `#` の形 (`"#かい"`) でもよい |
| `okuri` | 文字列 | 送りありのとき、打った送り仮名 (`"く"`)。分からなければ省く (その行のかなをすべて試す) |
| `before` | 文字列 | 読みの前の文字列。goda が渡すものをそのまま送る。文の切り出し (直前の `。．！？!?` と改行より後ろ、最大 40 字) は neoskkd が行う |
| `after` | 文字列 | 互換性のため受け取るが、順位の計算には使わない |
| `client` | 文字列 | `"goda"`、`"macskk"` など (英数字と `_` `-`)。neoskkd はクライアントごとにユーザー辞書を持ち、これで選ぶ。省略・それ以外の文字を含む名前は `"default"` |
| `n` | 整数 | 返す候補の数の上限。0 か省略ですべて |
| `no_user` | 真偽 | true ならユーザー辞書を使わない (語も確定の記録も)。クライアントのプライベートモード (macSKK の「プライベートモードでユーザー辞書を参照しない」) 用。`complete` でも使える。features の `"no_user"` |

## 応答

```json
{"id": 7, "candidates": [
  {"text": "効", "kind": "word", "from": "dict", "score": -0.42},
  {"text": "聞", "kind": "word", "from": "user", "score": -3.1},
  {"text": "利", "annotation": "気が利く", "kind": "word", "from": "dict"}
 ], "sure": true, "ms": 4.1}
```

| フィールド | 型 | 内容 |
| --- | --- | --- |
| `candidates` | 配列 | 並べ替えた候補。無ければ省く |
| `candidates[].text` | 文字列 | 候補の語。注釈は付けない。送りありは語幹 (`"多"` であって `"多い"` ではない)。SKK-JISYO で `(concat "a\057b")` と書かれた語は、ほどいた実際の文字 (`"a/b"`) |
| `candidates[].annotation` | 文字列 | 注釈 (`;` より後ろ、ほどいたもの)。無ければ省く |
| `candidates[].kind` | 文字列 | `"word"`、`"numeric"` (数値変換のテンプレート `"第#1回"`)、`"lisp"` (Lisp の式そのもの)。展開・評価はクライアントの仕事 |
| `candidates[].from` | 文字列 | `"user"` (ユーザー辞書) か `"dict"` (システム辞書) |
| `candidates[].score` | 数 | 並べ替えに使った総合点 (大きいほど上)。点数を付けた候補 (上位 k 個、既定 12) だけに付く |
| `sure` | 真偽 | neoskkd が 1 位に自信があるとき true (下記)。false のときは省く |
| `ms` | 数 | neoskkd の中でかかった時間 (ミリ秒) |
| `error` | 文字列 | 失敗したときだけ。そのときほかのフィールドは無い |

### 候補の並び

1. 各候補に事前の点数を付けて並べる: `prior = w_user·log(1+確定回数)·2^(−その後の確定数/半減期) − w_rank·log(1+辞書順位)` (`--w-user` 既定 1.6、`--half-life` 既定 1000 回、`--w-rank` 既定 1.0)。「その後の確定数」は、その語を最後に確定してから、ほかの語も含めて何回確定したか (全端末)。使っていない間は薄れない。
   - 辞書順位はシステム辞書 (`--dict` の順) の中の位置。送りありは、送り仮名別のブロック (`[く/効/]`) のうち `okuri` に合うものを先に置いた順。ユーザー辞書にしかない語 (単語登録した語) は順位の減点なし。
   - 確定回数と最後の確定は、ユーザー辞書の記録 (全端末の合計、最後の削除より後) から。`okuri` を付けて確定した記録があれば、それを使う。確定したことのない語は加点なし。
   - 学習した語を無条件に先頭へ出すことはしない。1 回確定した直後の語は、辞書の 3 番目までなら 1 番目を抜く程度の加点になる。
2. 今の文が空でなければ、この並びの上位 k 個を `score = モデルの点数 + prior / 2 + 辞書の表現との一致点` で評価する。
   - 前文の末尾 2〜8 文字と候補の表記をつないでシステム辞書の語に一致し、その見出しが今回の読みで終われば 5 点を加える。送りありは入力された送り仮名を含めて比較し、送り仮名が不明なら加点しない。
   - shuntelligence: 読み (送りありは語幹＋送り仮名) を文脈付きで変換した上位 40 経路のうち、候補 (＋送り仮名) と同じ表記の経路のコスト ÷ 1000 の符号を変えたもの。経路に無い候補は最も悪い経路より 2 低い。
   - zenz: 候補 (＋送り仮名) の対数確率。
   - 数値変換・Lisp の候補には付けず、付けた候補の平均を使って元の辺りに残す。
3. 点数の順に並べ、k 個より後ろは元の順で後ろに付ける。
4. 今の文が空、モデルがまだ読み込み中、点数を付けられる候補が 2 つ未満のときは、1 の並びのまま返す (`score` 無し、`sure` は false)。文脈が無いときは、学習した語が加点で上がる。
   - モデルが `--budget` (既定 400 ms) のうちに答えないときも、1 の並びで返す (メモリが足りずモデルがスワップに出され、1 回が数秒かかるときのため。クライアントは 1 秒ほどで諦めるので、候補が何も出ないよりよい)。モデルの計算は裏で終わらせ、その答えは捨てる。0 で待ち続ける。

### sure

`sure` は、今の文が空でなく、1 位に点数が付いていて、1 位と 2 位の点数の差が margin (`--margin` 既定 2.0) 以上のとき true。

goda-skk では `engine.Prefer` で包むと、sure のときだけ 1 位が前の辞書の順より前に出る。goda-skk.vim v0.23.0 は自分のユーザー辞書が学習した候補を先頭から動かさないが、neoskkd は goda のユーザー辞書を空にしておく ([userdict.md](userdict.md)) ので、neoskkd が唯一の辞書なら sure でなくても neoskkd の並びがそのまま出る。

## 補完 (complete)

```json
{"id": 8, "op": "complete", "prefix": "こうえんか", "client": "goda", "n": 100}
```

```json
{"id": 8, "entries": [
  {"word": "こうえんかい", "candidates": [{"text": "講演会", "kind": "word", "from": "dict"}]}
 ], "ms": 0.4}
```

- 読みが `prefix` で始まり、`prefix` より長い送りなしの見出しを、読みの順に `n` 個 (省略時 100) まで返す。ユーザー辞書の見出しも含む。
- 各見出しの候補は lookup の 1 と同じ順 (事前の点数の順) で、`score` は付けない。
- 起動直後、見出しの整列 (myhugejisyo で数秒) が終わるまでは、最初の complete がそれを待つ。

## ユーザー辞書を変える (learn / register / purge)

クライアント (IME) は、確定・単語登録・候補の削除をそのつど neoskkd に知らせる。ユーザー辞書は neoskkd だけが持ち、クライアントは自分のユーザー辞書を持たない (持つと、学習した語を無条件に先頭に置くことになる)。学習した語は lookup の並びで加点されるだけで、文脈によっては後ろに回る ([候補の並び](#候補の並び))。

```json
{"id": 11, "op": "learn", "type": "ari", "word": "きk", "okuri": "く", "client": "macskk", "candidate": {"text": "効"}}
{"id": 12, "op": "register", "type": "nasi", "word": "ねおすっく", "client": "macskk", "candidate": {"text": "neoskkd", "annotation": "辞書サーバー"}}
{"id": 13, "op": "purge", "type": "nasi", "word": "こうえん", "client": "macskk", "candidate": {"text": "公演"}}
```

```json
{"id": 11}
```

| op | いつ送るか | neoskkd がすること |
| --- | --- | --- |
| `learn` | 変換・補完の候補を確定したとき (次の候補に進んだだけのときは送らない) | その候補の確定を 1 回記録する。`okuri` があれば、その送り仮名のブロック (`[く/効/]`) にも記録する |
| `register` | 単語登録したとき | `learn` と同じく確定を記録する (辞書に無い語でも候補になる)。登録と確定を見分けたい将来のために op を分けている |
| `purge` | 候補をユーザー辞書から消したとき | その語の確定を、送り仮名のブロックのものも含めて消す。システム辞書の候補は消えない (順位の加点が無くなるだけ) |

- フィールドは lookup と同じ意味 (`type`・`word`・`okuri`・`client`)。`candidate` は lookup の応答の候補と同じ形で、`text` は必須、`annotation` は任意、`kind` は省略で `"word"`。`purge` は `text` だけを見る。
- 応答は `{"id": N}`、失敗したときは `error` (読みや候補が無い、`type` が `ari` なのに子音で終わらない など)。
- 送りありの `word` は送り仮名の子音で終わる見出し (`"きk"`)、`candidate.text` は語幹 (`"効"`)。lookup の応答と同じ。
- 数値変換の候補はテンプレートのまま送る (`{"word": "#かい", "candidate": {"text": "第#1回", "kind": "numeric"}}`)。
- 文脈 (`before`) は付けなくてよい。付けても今は使わない。

## ユーザー辞書を見る (user_list)

```json
{"id": 14, "op": "user_list", "client": "macskk", "prefix": "こう", "n": 100}
```

```json
{"id": 14, "entries": [
  {"type": "nasi", "word": "こうえん", "candidates": [{"text": "講演", "annotation": "lecture", "kind": "word", "from": "user", "count": 3}]}
 ]}
```

- `prefix` で始まる見出しを、見出しの順に `n` 個 (省略ですべて) 返す。送りありも含み、`type` で分かる。
- 候補は最後に確定した順で、`count` は確定の回数 (全端末の合計、最後の削除より後)。辞書の管理画面や書き出しに使う。

## ユーザー辞書を逆引きする (reverse)

```json
{"id": 15, "op": "reverse", "client": "macskk", "candidate": {"text": "講演"}}
```

```json
{"id": 15, "entries": [
  {"type": "nasi", "word": "こうえん", "candidates": [{"text": "講演", "annotation": "lecture", "kind": "word", "from": "user", "count": 3}]}
 ]}
```

- ユーザー辞書の見出しのうち、`candidate.text` を候補に持つものを、その候補を最後に確定した順 (新しい順) に返す。各見出しの `candidates` はその候補 1 つだけ。`n` で上限。
- システム辞書は引かない。クライアントの再変換 (選んだ文字列から読みを引く) に使う。features の `"reverse"`。

## クライアントのファイルを取り込む (オプトイン)

`learn` などを送れないクライアント (今の goda-skk.vim) のために、そのクライアントが自分で書くユーザー辞書のファイルを neoskkd が取り込める。**既定では取り込まない。** neoskkd を `--take-user-dict CLIENT=PATH` で起動したときだけ、PATH に書かれた学習を `learn` として記録し、ファイルを空の辞書に差し替える ([userdict.md](userdict.md))。

## ユーザー辞書の同期 (user_ops / user_apply)

neoskkd はユーザー辞書を「候補の確定・削除の操作の記録」として持つ ([userdict.md](userdict.md))。neoskkd どうしの同期は別の HTTP の口 (`--sync-listen` / `--sync-peer`、[sync.md](sync.md)) で行う。この 2 つはソケットから操作を出し入れする口で、手で控えを取ったり別の仕組みで同期したりするときに使う。`client` でユーザー辞書を選ぶのは lookup と同じ。

```json
{"id": 9, "op": "user_ops", "client": "goda", "since": 0}
```

```json
{"id": 9, "device": "mac-3f9a1c20", "ops": [
  {"kind": "confirm", "midashi": "こうえん", "word": "講演", "raw": "講演;lecture", "t": 1796000000000000000, "dev": "mac-3f9a1c20"},
  {"kind": "delete", "ari": true, "midashi": "きk", "block": "く", "word": "聞", "t": 1796000000000000001, "dev": "mac-3f9a1c20"}
 ]}
```

- `since` より後の時刻 (`t`) の操作を、記録した順に返す。0 で全部。記録をまとめたあとは、先頭に `horizon` と `folded` (候補ごとの要約) の行が入る ([userdict.md](userdict.md))。`user_apply` はこれも受け付ける。
- 操作のフィールド: `kind` (`confirm` か `delete`)、`ari` (送りあり)、`midashi` (`"おおi"`)、`block` (送り仮名ブロックの送り仮名、`"い"`。見出しの候補なら無し)、`word` (注釈を除いた語)、`raw` (confirm のとき、SKK-JISYO の書き方の候補 `"講演;lecture"`)、`t` (ハイブリッド論理時計のナノ秒)、`dev` (端末名)。
- `device`: この neoskkd の端末名。

```json
{"id": 10, "op": "user_apply", "client": "goda", "ops": [ ... ]}
```

- ほかの端末の操作を取り込む。同じ操作を何度送っても、どの順で送っても結果は同じ。次の lookup から並びに効く。
- 応答は `{"id": 10, "device": "..."}`、失敗は `error`。

## 状態 (health)

```json
{"id": 1, "op": "health"}
```

```json
{"id": 1, "ready": true, "version": 1, "features": ["lookup", "okuri", "annotation", "client", "complete", "user_ops", "learn", "user_list", "no_user", "reverse"],
 "model": "shuntelligence-open-S9", "dicts": ["/home/me/.skk/SKK-JISYO.myhugejisyo.utf8"]}
```

- `ready`: モデルを読み終えたか。起動直後は false で、その間の lookup は辞書の順のまま返る。
- `version`: EGDP の版 (`protocol.Version`)。
- `features`: 使える機能の一覧。クライアントはこれを見て使い分ける。

## 拡張の約束

- 受け手は知らないフィールドを無視する。
- 既存のフィールドの意味は変えない。変えるときは新しい名前で足し、`features` に名前を足す。
- 候補はオブジェクトなので、項目を後から足せる。`/` `;` `"` は JSON の中でそのまま書け、SKK-JISYO のようなエスケープは要らない。

後から足す予定のもの (実装計画の「互換性」の節より):

| 論点 | 今の扱い | 足すもの |
| --- | --- | --- |
| 送り仮名の厳密な区別 | `okuri` を送り仮名込みで評価して並びで区別する。辞書の送り仮名ブロックは内部表現に残す | 候補に `okuri` (合う送り仮名の一覧)、問い合わせに `strict_okuri` |
| 注釈 | `annotation` (文字列) | `annotations` (構造のある配列) |
| 数値変換 | `kind: "numeric"` でそのまま | `template` |
| 辞書の出どころ | `from` (`user` / `dict`) | 辞書名と、health に辞書ごとのメタデータ (名前・版・ライセンス) |

## 例

```sh
neoskkd lookup --before 教授の こうえん
neoskkd lookup --okuri く --before 薬が きk
neoskkd lookup --health
# ソケットに直接
printf '{"id":1,"op":"lookup","word":"こうえん","before":"教授の"}\n' | nc -U ~/.local/state/neoskkd/neoskkd.sock
```
