// The functions of third_party/shuntelligence/engine.h that this package
// calls, declared for C (engine.h is C++).
#include <stddef.h>
#include <stdint.h>

typedef struct kkc_engine kkc_engine;
kkc_engine *kkc_open_files(const char *lex_path, const char *model_path);
void kkc_close(kkc_engine *e);
void kkc_set_threads(kkc_engine *e, int n);
void kkc_set_latin_mid2(kkc_engine *e, int on);
int kkc_set_variants(kkc_engine *e, const uint16_t *tsv, int n);
void kkc_set_right_ctx(kkc_engine *e, const uint16_t *text, int n);
int kkc_has_right_ctx(kkc_engine *e);
int kkc_convert(kkc_engine *e, const uint16_t *ctx, int nctx, const uint16_t *kana, int nk,
		int maxout, int use_model, uint16_t *out, int cap);
int kkc_last_paths(kkc_engine *e, int pmax, double *costs, int32_t *counts, int32_t *ends, int32_t *lens, int wcap,
		uint16_t *text, int tcap);
