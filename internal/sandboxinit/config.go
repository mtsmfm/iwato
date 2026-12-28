//go:build linux

package sandboxinit

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"golang.org/x/sys/unix"
)

// relayConfig is what the relay gets of it, over a pipe: arguments and the
// environment can be read by the sandbox's programs.
type relayConfig struct {
	Sandbox, Secret, Run string
}

// readConfig returns nil when there is no file.
func readConfig(path string, owner int) (*Config, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return nil, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || int(st.Uid) != owner || st.Mode&0o077 != 0 {
		return nil, fmt.Errorf("%s is not root's alone", path)
	}
	var c Config
	if err := json.NewDecoder(io.LimitReader(f, 64<<10)).Decode(&c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if c.Sandbox == "" || c.Secret == "" {
		return nil, fmt.Errorf("%s has no sandbox or secret", path)
	}
	return &c, checkCA(c.CA)
}
