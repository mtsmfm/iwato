// Package worker is the tunnel between the owner's iwato-netd and a rented
// worker (ADR 0053): TLS 1.3 on the worker's public port, each side known by a
// key made for the rental, and internal/mux in it. A stream's first byte says what
// it is: a request to the worker's daemon (internal/termd), an SSH connection
// above all, or the lease, how long the machine may go on.
package worker

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math/big"
	"net"
	"slices"
	"sync"
	"time"

	"iwato/internal/mux"
)

// Config is what a worker is started with, in JSON.
type Config struct {
	Key   ed25519.PrivateKey `json:"key"`
	Owner ed25519.PublicKey  `json:"owner"`
	Port  uint16             `json:"port"`
	// Closed: the provider lets nothing out of the machine, whose kernel has
	// not what the worker's own isolation needs (ADR 0061).
	Closed bool `json:"closed,omitempty"`
}

// Owner is the owner's side of the same rental.
type Owner struct {
	Key    ed25519.PrivateKey `json:"key"`
	Worker ed25519.PublicKey  `json:"worker"`
}

// Text is the config as a variable's value that any provider's API takes.
func (c Config) Text() string {
	b, _ := json.Marshal(c)
	return base64.StdEncoding.EncodeToString(b)
}

// ParseConfig reads Text. Its errors tell nothing of the key.
func ParseConfig(s string) (Config, error) {
	var c Config
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || json.Unmarshal(b, &c) != nil || c.Port == 0 || len(c.Key) != ed25519.PrivateKeySize || len(c.Owner) != ed25519.PublicKeySize {
		return c, errors.New("not a worker's configuration")
	}
	return c, nil
}

// Pair makes the keys of a rental.
func Pair(port uint16) (Owner, Config, error) {
	ownerPub, ownerKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return Owner{}, Config{}, err
	}
	workerPub, workerKey, err := ed25519.GenerateKey(rand.Reader)
	return Owner{Key: ownerKey, Worker: workerPub}, Config{Key: workerKey, Owner: ownerPub, Port: port}, err
}

const (
	handshakeWait = 10 * time.Second
	// maxConns bounds the connections, those of strangers included.
	maxConns = 256
)

// tunnelName is in every tunnel's certificates; the keys tell who it is.
const tunnelName = "worker.iwato.internal"

// keyed is TLS that knows the peer by its key alone: the only authority is one
// with that key, which signed the peer's own certificate.
func keyed(key ed25519.PrivateKey, peer ed25519.PublicKey) (*tls.Config, error) {
	if len(key) != ed25519.PrivateKeySize || len(peer) != ed25519.PublicKeySize {
		return nil, errors.New("invalid tunnel keys")
	}
	template := x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: tunnelName}, DNSNames: []string{tunnelName}, NotBefore: time.Unix(0, 0), NotAfter: time.Unix(1<<34, 0)}
	own, err := x509.CreateCertificate(rand.Reader, &template, &template, key.Public(), key)
	if err != nil {
		return nil, err
	}
	template.DNSNames = nil // Verify takes one with the same names and key for the peer's own
	template.IsCA, template.BasicConstraintsValid, template.KeyUsage = true, true, x509.KeyUsageCertSign
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, peer, key) // who signed an authority is not looked at
	if err != nil {
		return nil, err
	}
	authority, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	known := x509.NewCertPool()
	known.AddCert(authority)
	return &tls.Config{
		MinVersion:             tls.VersionTLS13,
		Certificates:           []tls.Certificate{{Certificate: [][]byte{own}, PrivateKey: key}},
		ServerName:             tunnelName,
		RootCAs:                known,
		ClientCAs:              known,
		ClientAuth:             tls.RequireAndVerifyClientCert,
		SessionTicketsDisabled: true,
	}, nil
}

// Client opens the tunnel on a connection to the worker's port, which it
// closes when that fails.
func (o Owner) Client(ctx context.Context, c net.Conn) (*mux.Session, error) {
	config, err := keyed(o.Key, o.Worker)
	if err != nil {
		c.Close()
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, handshakeWait)
	defer cancel()
	t := tls.Client(c, config)
	if err := t.HandshakeContext(ctx); err != nil {
		c.Close()
		return nil, err
	}
	return mux.Client(t), nil
}

// crowd is the oldest connection of the address with the most of them: one that
// opens many pushes out its own.
func crowd(conns []net.Conn) int {
	from := func(c net.Conn) string {
		host, _, _ := net.SplitHostPort(c.RemoteAddr().String())
		return host
	}
	count := map[string]int{}
	for _, c := range conns {
		count[from(c)]++
	}
	oldest, most := 0, 0
	for i, c := range conns {
		if n := count[from(c)]; n > most {
			oldest, most = i, n
		}
	}
	return oldest
}

// Serve hands each of the owner's connections to serve, until ln closes.
func (c Config) Serve(ln net.Listener, serve func(io.ReadWriteCloser)) error {
	config, err := keyed(c.Key, c.Owner)
	if err != nil {
		return err
	}
	var mu sync.Mutex
	open, shaking := 0, []net.Conn(nil) // the oldest first
	for {
		conn, err := ln.Accept()
		if errors.Is(err, net.ErrClosed) {
			return nil
		}
		if err != nil {
			log.Printf("accepting a connection: %v", err)
			time.Sleep(50 * time.Millisecond)
			continue
		}
		mu.Lock()
		if open >= maxConns && len(shaking) == 0 {
			mu.Unlock()
			conn.Close()
			continue
		}
		if open >= maxConns { // not the new one: strangers would keep the owner out
			i := crowd(shaking)
			shaking[i].Close()
			shaking = slices.Delete(shaking, i, i+1)
		}
		open++
		shaking = append(shaking, conn)
		mu.Unlock()
		go func() {
			defer func() {
				conn.Close()
				mu.Lock()
				defer mu.Unlock()
				open--
			}()
			ctx, cancel := context.WithTimeout(context.Background(), handshakeWait)
			defer cancel()
			t := tls.Server(conn, config)
			err := t.HandshakeContext(ctx)
			mu.Lock()
			i := slices.Index(shaking, conn)
			if i >= 0 {
				shaking = slices.Delete(shaking, i, i+1)
			}
			mu.Unlock()
			if err == nil && i >= 0 {
				serve(t)
			}
		}()
	}
}
