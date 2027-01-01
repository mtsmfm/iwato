package app

import (
	"strings"

	"iwato/internal/netd"
	"iwato/internal/rent"
)

type workerImage struct {
	name, ref, has string
	gb             float64 // compressed, as downloaded
}

// workerImages are the official images a worker can start from. Their programs
// run as root with the network open before iwato-init closes it, so only images
// named here by digest are used, never one an agent names. All are amd64 Ubuntu
// 24.04 without an entrypoint, as worker.Boot needs; the CUDA ones are for
// rent.MinCUDA.
var workerImages = []workerImage{
	{"ubuntu", "ubuntu:24.04@sha256:2cdbdced2e493da98397988c0b9d4da21e8d4e4294a9bda51ee17d2df95e246a", "Ubuntu 24.04", 0.03},
	{"pytorch", "pytorch/pytorch:2.11.0-cuda12.8-cudnn9-runtime@sha256:eee11b3b3872a8c838e35ef48f08b2d5def2080902c7f666831310ca1a0ef2be", "Ubuntu 24.04, PyTorch 2.11 with CUDA 12.8 (no nvcc)", 4.3},
	{"cuda", "nvidia/cuda:12.8.2-devel-ubuntu24.04@sha256:38ce689230907646c84d57c37653259f8a021ba8c1b1525fa2a0d9654cc895e0", "Ubuntu 24.04, the CUDA 12.8 toolkit with nvcc", 5.1},
}

// toolsGB is what else a machine downloads at its start, and what measuring its
// line takes.
const toolsGB = 0.6

// imageFor is the image an agent asked for, by default one for its need.
func imageFor(name string, n rent.Need) (workerImage, error) {
	if name == "" {
		if name = "ubuntu"; n.WantsGPU() {
			name = "pytorch"
		}
	}
	var names []string
	for _, i := range workerImages {
		if i.name == name {
			return i, nil
		}
		names = append(names, i.name)
	}
	return workerImage{}, &workerRefusal{"no_such_image", "image is one of: " + strings.Join(names, ", ")}
}

func shownImages() (out []netd.WorkerImage) {
	for _, i := range workerImages {
		out = append(out, netd.WorkerImage{Name: i.name, Has: i.has})
	}
	return out
}
