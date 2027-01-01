//go:build llama

package main

import (
	"github.com/gw31415/neoskkd/internal/jisyo"
	"github.com/gw31415/neoskkd/internal/zenz"
)

func init() { backends["zenz"] = loadZenz }

func loadZenz(c *common) (scorer, error) {
	zenz.Verbose = c.llamaV
	p := zenz.Params{Path: jisyo.ExpandHome(c.model), GPULayers: &c.gpuLayers, Threads: c.threads, Pre: c.pre}
	p.RightContext = new(false)
	return zenz.Load(p)
}
