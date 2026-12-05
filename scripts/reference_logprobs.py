"""M0: 試作 zenzserv (llama-cpp-python 0.3.38) の対数確率を testdata/logprobs.json に書く。

    python -I scripts/reference_logprobs.py ~/src/zenzserv MODEL.gguf > testdata/logprobs.json

Go 版 (internal/model) は同じ入力で ±0.05 以内になることを確かめる (model_test.go)。
"""

import json
import sys

sys.path.insert(0, sys.argv[1])
from zenzserv.scorer import Variant, ZenzScorer  # noqa: E402

CASES = [
    ("またとない", [("きかい", c) for c in ["機会", "機械", "奇怪", "器械", "棋界"]]),
    ("工場の", [("きかい", c) for c in ["機会", "機械", "奇怪", "器械"]]),
    ("教授の", [("こうえん", c) for c in ["公園", "講演", "公演", "後援", "好演"]]),
    ("", [("こうえん", c) for c in ["公園", "講演", "公演"]]),
    ("薬が", [("きく", c + "く") for c in ["聞", "効", "利", "菊", "聴"]]),
    ("人が", [("おおい", c + "い") for c in ["多", "大", "覆"]]),
]

s = ZenzScorer(sys.argv[2], n_gpu_layers=0)
out = []
for left, cands in CASES:
    variants = [[Variant(r, o)] for r, o in cands]
    lps, _ = s.score(left, "", variants)
    out.append({
        "left": left,
        "variants": [[{"Reading": v.reading, "Output": v.output} for v in vs] for vs in variants],
        "want": [round(x, 5) for x in lps],
    })
json.dump(out, sys.stdout, ensure_ascii=False, indent=1)
print()
