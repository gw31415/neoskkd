# neoskkd
#   make            neoskkd (shuntelligence only)
#   make llama      llama.cpp (third_party/llama.cpp) for the zenz backend
#   make zenz       neoskkd with zenz too (after make llama)
#   make models     the models into $(MODELS)
#   make test

GO      ?= go
MODELS  ?= $(HOME)/.local/share/neoskkd
UNAME   := $(shell uname -s)
LLAMA   := third_party/llama.cpp
LLAMA_FLAGS := -DBUILD_SHARED_LIBS=OFF -DLLAMA_BUILD_TESTS=OFF -DLLAMA_BUILD_TOOLS=OFF \
	-DLLAMA_BUILD_EXAMPLES=OFF -DLLAMA_BUILD_SERVER=OFF -DLLAMA_BUILD_COMMON=OFF \
	-DGGML_OPENMP=OFF -DCMAKE_BUILD_TYPE=Release
ifeq ($(UNAME),Darwin)
LLAMA_FLAGS += -DGGML_METAL=ON -DGGML_BLAS=OFF
endif

.PHONY: neoskkd zenz llama models test clean
neoskkd:
	$(GO) build -o bin/neoskkd ./cmd/neoskkd

zenz: $(LLAMA)/build/src/libllama.a
	$(GO) build -tags llama -o bin/neoskkd ./cmd/neoskkd

llama: $(LLAMA)/build/src/libllama.a
$(LLAMA)/build/src/libllama.a:
	git submodule update --init $(LLAMA)
	cmake -S $(LLAMA) -B $(LLAMA)/build $(LLAMA_FLAGS)
	cmake --build $(LLAMA)/build -j --target llama

models:
	scripts/fetch-models.sh $(MODELS)

test:
	$(GO) test ./...

clean:
	rm -rf bin $(LLAMA)/build
