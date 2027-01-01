//go:build llama

package zenz

// The binding to llama.cpp (third_party/llama.cpp, a git submodule pinned to
// a release): `make llama` builds its static libraries into
// third_party/llama.cpp/build, which are linked here. Only the few functions
// neoskkd needs are bound, through small C helpers that keep the structs of
// llama.h (passed by value) on the C side.

/*
#cgo CFLAGS: -I${SRCDIR}/../../third_party/llama.cpp/include -I${SRCDIR}/../../third_party/llama.cpp/ggml/include -Wno-deprecated-declarations
#cgo !llama_shared LDFLAGS: -L${SRCDIR}/../../third_party/llama.cpp/build/src -L${SRCDIR}/../../third_party/llama.cpp/build/ggml/src
#cgo !llama_shared LDFLAGS: -lllama -lggml -lggml-cpu -lggml-base -lm
#cgo llama_shared LDFLAGS: -lllama -lggml -lggml-base
#cgo linux,llama_shared CFLAGS: -DZM_DYNAMIC_CPU
#cgo linux LDFLAGS: -lstdc++ -lpthread -ldl
#cgo darwin,!llama_shared LDFLAGS: -L${SRCDIR}/../../third_party/llama.cpp/build/ggml/src/ggml-metal -lggml-metal -lc++ -framework Foundation -framework Metal -framework MetalKit

#include <stdlib.h>
#include <string.h>
#include "llama.h"

static void zm_quiet(enum ggml_log_level level, const char *text, void *data) {}

static void zm_init(int verbose) {
	if (!verbose) llama_log_set(zm_quiet, NULL);
#ifdef ZM_DYNAMIC_CPU
        // Release builds on Linux ship the CPU kernels as separate plugins.
        // Never search the current working directory for shared objects.
        const char *dir = getenv("NEOSKKD_GGML_DIR");
        if (dir && dir[0] == '/') ggml_backend_load_all_from_path(dir);
#endif
        llama_backend_init();
}

// zm_load reads the model, its pre-tokenizer read as olmo: the gguf of zenz
// names that of azooKey's llama.cpp ("gpt2-small-japanese-char"), which is
// the same regular expression.
static struct llama_model *zm_load(const char *path, int ngl, const char *pre) {
	static struct llama_model_kv_override ov[2];
	memset(ov, 0, sizeof ov);
	struct llama_model_params mp = llama_model_default_params();
	mp.n_gpu_layers = ngl;
	if (pre && pre[0]) {
		ov[0].tag = LLAMA_KV_OVERRIDE_TYPE_STR;
		strncpy(ov[0].key, "tokenizer.ggml.pre", sizeof ov[0].key - 1);
		strncpy(ov[0].val_str, pre, sizeof ov[0].val_str - 1);
		mp.kv_overrides = ov;
	}
	return llama_model_load_from_file(path, mp);
}

static struct llama_context *zm_context(struct llama_model *m, int n_ctx, int n_seq, int n_threads) {
	struct llama_context_params p = llama_context_default_params();
	p.n_ctx = n_ctx;
	p.n_batch = n_ctx;
	p.n_ubatch = 512;
	p.n_seq_max = n_seq;
	p.kv_unified = true;
	if (n_threads > 0) {
		p.n_threads = n_threads;
		p.n_threads_batch = n_threads;
	}
	return llama_init_from_model(m, p);
}

static struct llama_batch *zm_batch(int n) {
	struct llama_batch *b = malloc(sizeof *b);
	*b = llama_batch_init(n, 0, 1);
	return b;
}

static void zm_batch_free(struct llama_batch *b) {
	llama_batch_free(*b);
	free(b);
}

static int zm_decode(struct llama_context *ctx, struct llama_batch *b,
		const int32_t *tok, const int32_t *pos, const int32_t *seq, const int8_t *logits, int n) {
	for (int i = 0; i < n; i++) {
		b->token[i] = tok[i];
		b->pos[i] = pos[i];
		b->n_seq_id[i] = 1;
		b->seq_id[i][0] = seq[i];
		b->logits[i] = logits[i];
	}
	b->n_tokens = n;
	return llama_decode(ctx, *b);
}

static int zm_tokenize(const struct llama_model *m, const char *text, int len, int32_t *out, int max, int special) {
	return llama_tokenize(llama_model_get_vocab(m), text, len, out, max, false, special);
}

static int zm_n_vocab(const struct llama_model *m) {
	return llama_vocab_n_tokens(llama_model_get_vocab(m));
}

static void zm_clear(struct llama_context *ctx) { llama_memory_clear(llama_get_memory(ctx), true); }
static void zm_seq_rm(struct llama_context *ctx, int seq, int p0, int p1) { llama_memory_seq_rm(llama_get_memory(ctx), seq, p0, p1); }
static void zm_seq_cp(struct llama_context *ctx, int src, int dst, int p0, int p1) { llama_memory_seq_cp(llama_get_memory(ctx), src, dst, p0, p1); }
*/
import "C"

import (
	"errors"
	"fmt"
	"sync"
	"unsafe"
)

var initOnce sync.Once

// Verbose lets llama.cpp log (set before Load).
var Verbose bool

// llama is a model and its context. It is not safe for concurrent use.
type llama struct {
	model  *C.struct_llama_model
	ctx    *C.struct_llama_context
	batch  *C.struct_llama_batch
	nVocab int
	nCtx   int
	nSeq   int
}

func openLlama(path string, gpuLayers, nCtx, nSeq, threads int, pre string) (*llama, error) {
	initOnce.Do(func() {
		v := 0
		if Verbose {
			v = 1
		}
		C.zm_init(C.int(v))
	})
	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))
	cpre := C.CString(pre)
	defer C.free(unsafe.Pointer(cpre))
	m := C.zm_load(cpath, C.int(gpuLayers), cpre)
	if m == nil {
		return nil, fmt.Errorf("cannot load the model %s", path)
	}
	ctx := C.zm_context(m, C.int(nCtx), C.int(nSeq), C.int(threads))
	if ctx == nil {
		C.llama_model_free(m)
		return nil, errors.New("cannot make the context of the model")
	}
	return &llama{
		model: m, ctx: ctx, batch: C.zm_batch(C.int(nCtx)),
		nVocab: int(C.zm_n_vocab(m)), nCtx: nCtx, nSeq: nSeq,
	}, nil
}

func (l *llama) close() {
	if l.batch != nil {
		C.zm_batch_free(l.batch)
		l.batch = nil
	}
	if l.ctx != nil {
		C.llama_free(l.ctx)
		l.ctx = nil
	}
	if l.model != nil {
		C.llama_model_free(l.model)
		l.model = nil
	}
}

// tokenize gives the tokens of text, without BOS; special parses the
// special tokens ("</s>").
func (l *llama) tokenize(text string, special bool) ([]int32, error) {
	if text == "" {
		return nil, nil
	}
	ctext := C.CString(text)
	defer C.free(unsafe.Pointer(ctext))
	sp := C.int(0)
	if special {
		sp = 1
	}
	buf := make([]int32, len(text)+8)
	n := C.zm_tokenize(l.model, ctext, C.int(len(text)), (*C.int32_t)(unsafe.Pointer(&buf[0])), C.int(len(buf)), sp)
	if n < 0 {
		return nil, fmt.Errorf("tokenize %q: %d", text, n)
	}
	return buf[:n], nil
}

// item is a token of a batch.
type item struct {
	tok, pos, seq int32
	logits        bool
}

func (l *llama) decode(items []item) error {
	if len(items) == 0 {
		return nil
	}
	if len(items) > l.nCtx {
		return fmt.Errorf("batch of %d tokens (max %d)", len(items), l.nCtx)
	}
	n := len(items)
	tok := make([]int32, n)
	pos := make([]int32, n)
	seq := make([]int32, n)
	lg := make([]int8, n)
	for i, it := range items {
		tok[i], pos[i], seq[i] = it.tok, it.pos, it.seq
		if it.logits {
			lg[i] = 1
		}
	}
	rc := C.zm_decode(l.ctx, l.batch,
		(*C.int32_t)(unsafe.Pointer(&tok[0])), (*C.int32_t)(unsafe.Pointer(&pos[0])),
		(*C.int32_t)(unsafe.Pointer(&seq[0])), (*C.int8_t)(unsafe.Pointer(&lg[0])), C.int(n))
	if rc != 0 {
		return fmt.Errorf("llama_decode: %d", int(rc))
	}
	return nil
}

// logits are those of the i-th token of the last batch (valid until the
// next decode).
func (l *llama) logits(i int) []float32 {
	p := C.llama_get_logits_ith(l.ctx, C.int32_t(i))
	return unsafe.Slice((*float32)(unsafe.Pointer(p)), l.nVocab)
}

func (l *llama) clear()                { C.zm_clear(l.ctx) }
func (l *llama) seqRm(seq, p0, p1 int) { C.zm_seq_rm(l.ctx, C.int(seq), C.int(p0), C.int(p1)) }
func (l *llama) seqCp(src, dst, p0, p1 int) {
	C.zm_seq_cp(l.ctx, C.int(src), C.int(dst), C.int(p0), C.int(p1))
}
