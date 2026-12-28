//go:build linux

package netd

import (
	"crypto/aes"
	"crypto/cipher"
	"errors"
)

var errSealed = errors.New("damaged, or sealed with another key")

// vault seals what netd keeps in its volume. Its key is Iwato's, which hands it
// to each netd that starts: a copy of the volume alone shows no secret.
type vault struct{ aead cipher.AEAD }

func newVault(key []byte) (*vault, error) {
	if len(key) != 32 {
		return nil, errors.New("the key has not 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	return &vault{aead}, err
}

// seal is for a file of that name: under another it does not open.
func (v *vault) seal(name string, b []byte) []byte {
	return v.aead.Seal(nil, nil, b, []byte(name))
}

func (v *vault) open(name string, b []byte) ([]byte, error) {
	b, err := v.aead.Open(nil, nil, b, []byte(name))
	if err != nil {
		return nil, errSealed
	}
	return b, nil
}
