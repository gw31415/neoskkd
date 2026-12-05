# shuntelligence エンジン Open v1

shuntelligenceのモデルを動かすかな漢字変換エンジンです。shunti IMEのWindows・Linux・Android・HarmonyOS版が使っているものと同じコードで、標準ライブラリだけで動くC++17です。

## ファイル

| ファイル | 中身 |
|-|-|
| `engine.cpp` | エンジン本体 |
| `engine.h` | 外から呼ぶ関数の一覧と説明 |
| `engine_simd.h`・`engine_avx2.cpp` | x86のAVX2 + FMA版の行列計算。CPUが対応している時だけ使う |
| `example.cpp` | 読みを変換して上位5件を出す例 |
| `readings.txt` | 例で変換する読み |
| `expected/` | 4つのモデルで`readings.txt`を変換した時の出力。クリーン辞書と表記ゆれの表を使った場合 |
| `build_msvc.bat` | MSVCで例をビルドする |
| `AGENTS.md` | このコードを扱うAIエージェント向けの説明 |

## ビルド

MSVCでは、Visual Studio 2022のDeveloper Command Promptで次を実行します。

```
build_msvc.bat
```

GCC・Clangでは次のとおりです。`engine_avx2.cpp`は要りません。`engine.cpp`が`engine_simd.h`を直接読み、関数ごとにAVX2を有効にします。

```
g++ -O2 -std=c++17 -pthread example.cpp engine.cpp -o example
```

## 使い方

```
example kkc_lex_clean.bin shuntelligence-open-S9.bin kkc_variants_clean.tsv < readings.txt
```

最小の呼び出しは次の4つです。文字列はすべてUTF-16です。

1. `kkc_open_files`で辞書とモデルを開く
2. `kkc_set_latin_mid2(e, 1)`を呼ぶ
3. `kkc_set_variants`で表記ゆれの表を渡す。無くても変換はできる
4. `kkc_convert`に左の文脈と読みを渡す。上位の候補が0区切りで返る

IMEとして使う時は、変換の前に次も渡すと精度が上がります。

- `kkc_set_keys`: 打ったキーの並び。英単語をローマ字のまま打った時に、英字の候補を出すのに使う
- `kkc_set_right_ctx`: カーソルより後ろの文

どちらも直後の1回の`kkc_convert`にだけ効きます。

## モデル

| モデル | 大きさ | 英字打ち分け | 打ち間違いの直し | 後ろの文脈 |
|-|-|-|-|-|
| M5 | 19.7 MB | あり | あり | あり |
| S9 | 8.3 MB | あり | あり | あり |
| XS6 | 2.7 MB | あり | あり | あり |
| PureXS2 | 2.7 MB | なし | なし | あり |

英字打ち分けは、ローマ字のまま打った英単語を英字の候補として出す働きです。S9・M5・XS6はこれをmid2という形で学習しているので、`kkc_set_latin_mid2(e, 1)`が要ります。PureXS2では呼んでも何も変わりません。

## 変換の流れ

`kkc_convert`は次の順に処理します。かっこ内は`engine.cpp`の中の関数名です。

1. ラティスを作る。辞書の語・かな・カタカナ・数のエッジに加え、打ち間違いを直した語、英字の語、確定済みの語の続きを足す (`edges`・`typo::add_edges`・`latin_edges`・`kata_continuation_edges`・`kanji_continuation_edges`)
2. 辞書のコストだけで1位を出し、ドラフトにする (`best_path`)
3. 左の文脈・読み・ドラフト・後ろの文脈を並べ、Transformerのエンコーダに1回通す (`encode`)
4. ラティスのエッジごとにスコアを付ける。スパンの表現と語の表現の内積を使う (`scores`)
5. スコアと辞書のコストを合わせ、K-best Viterbiで上位の候補を出す (`nbest`)
6. 候補を整える。数字の書き方、短い読みの並べ替え、英字の大文字小文字、日付・記号・絵文字の候補など

`use_model = 0`なら手順2〜4を飛ばし、辞書のコストだけで変換します。`use_model = 2`なら、まず辞書だけで変換し、1位と2位のコストの差が小さい時だけモデルを通します。

`engine.cpp`の中は、`// ------`で始まる行で区切ってあります。辞書の読み込み、数の読み、打ち間違いのエッジ、英字のエッジ、略語、数式、スコアラー、個人化、ユーザーごとに育つ小さいモデルの順です。

## ライセンス

MIT License。全文は`LICENSE`にあります。
