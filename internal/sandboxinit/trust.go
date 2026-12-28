//go:build linux

package sandboxinit

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/x509roots/fallback/bundle"
	"golang.org/x/sys/unix"
)

// netd inspects TLS with a CA of the sandbox's own. Programs learn of it from
// the environment (trustEnv) and, those that start without one, from the
// image's bundles.
const (
	caFile     = runDir + "/mitm-ca.pem" // the CA alone, for those that add it to their own
	bundleFile = runDir + "/ca.pem"      // the image's CAs and it
	caBegin    = "# BEGIN Iwato's CA (rewritten at each start)\n"
	caEnd      = "# END Iwato's CA\n"
)

var systemBundles = []string{
	"/etc/ssl/certs/ca-certificates.crt", // Debian, Alpine
	"/etc/pki/tls/certs/ca-bundle.crt",   // Fedora
	"/etc/ssl/ca-bundle.pem",             // openSUSE
	"/etc/ssl/cert.pem",
}

var trustEnv = []string{
	"SSL_CERT_FILE=" + bundleFile, "REQUESTS_CA_BUNDLE=" + bundleFile, "CURL_CA_BUNDLE=" + bundleFile,
	"GIT_SSL_CAINFO=" + bundleFile, "CARGO_HTTP_CAINFO=" + bundleFile,
	"NODE_EXTRA_CA_CERTS=" + caFile, "DENO_CERT=" + caFile,
}

func checkCA(ca string) error {
	b, rest := pem.Decode([]byte(ca))
	if b == nil || b.Type != "CERTIFICATE" || len(bytes.TrimSpace(rest)) > 0 {
		return errors.New("the CA is not one certificate")
	}
	c, err := x509.ParseCertificate(b.Bytes)
	if err != nil {
		return err
	}
	if !c.IsCA {
		return errors.New("the CA's certificate is not a CA's")
	}
	return nil
}

// installCA writes caFile and bundleFile and adds ca to the image's bundles.
func installCA(ca string, bundles []string, caFile, bundleFile string) error {
	ca = strings.TrimSpace(ca) + "\n"
	var image []byte
	done := map[string]bool{}
	for _, p := range bundles {
		// The usual path may be a link into /etc or /usr.
		real, err := filepath.EvalSymlinks(p)
		if errors.Is(err, fs.ErrNotExist) || done[real] {
			continue
		}
		if err != nil {
			return err
		}
		done[real] = true
		var st unix.Stat_t
		if err := unix.Lstat(real, &st); err != nil {
			return err
		}
		if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Size > 16<<20 {
			return fmt.Errorf("%s is not a CA bundle", real)
		}
		b, err := os.ReadFile(real)
		if err != nil {
			return err
		}
		b = withoutCA(b)
		if image == nil {
			image = b
		}
		if err := replaceFile(real, []byte(string(b)+caBegin+ca+caEnd)); err != nil {
			return err
		}
	}
	if image == nil {
		// Tools replace their own CAs by bundleFile's: connections netd does
		// not inspect need the public ones.
		for r := range bundle.Roots() {
			if r.Constraint != nil { // trusted in part, which a file cannot say
				continue
			}
			image = append(image, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: r.Certificate})...)
		}
	}
	return errors.Join(replaceFile(caFile, []byte(ca)), replaceFile(bundleFile, append(image, ca...)))
}

// withoutCA is a bundle without what an earlier start added.
func withoutCA(b []byte) []byte {
	before, rest, found := bytes.Cut(b, []byte(caBegin))
	if found {
		_, after, _ := bytes.Cut(rest, []byte(caEnd))
		b = append(bytes.Clone(before), after...)
	}
	if len(b) > 0 && b[len(b)-1] != '\n' {
		b = append(b, '\n')
	}
	return b
}

func replaceFile(path string, b []byte) error {
	tmp := path + ".iwato"
	_ = os.Remove(tmp)
	if err := writeSynced(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
