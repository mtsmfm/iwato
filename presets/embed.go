package presets

import "embed"

//go:embed *.yaml
var Files embed.FS

//go:embed providers/*.yaml
var ProviderFiles embed.FS
