// Package worker is the tunnel between the owner's iwato-netd and a rented
// worker (ADR 0053): TLS 1.3 on the worker's public port, each side known by a
// key made for the rental, and internal/mux in it. A stream carries a request
// to the worker's daemon (internal/termd), an SSH connection above all.
package worker

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log"
	"math/big"
	"net"
	"time"

	"iwato/internal/mux"
)

// Config is what a worker is started with, in JSON.
type Config struct {
	Key   ed25519.PrivateKey `json:"key"`
	Owner ed25519.PublicKey  `json:"owner"`
	Port  uint16             `json:"port"`
}

// Owner is the owner's side of the same rental.
type Owner struct {
	Key    ed25519.PrivateKey `json:"key"`
	Worker ed25519.PublicKey  `json:"worker"`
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
	maxConns = 64
)

// keyed is TLS that knows the peer by its key alone: the certificates only
// carry the keys.
func keyed(key ed25519.PrivateKey, peer ed25519.PublicKey) (*tls.Config, error) {
	if len(key) != ed25519.PrivateKeySize || len(peer) != ed25519.PublicKeySize {
		return nil, errors.New("invalid tunnel keys")
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Unix(0, 0), NotAfter: time.Unix(1<<34, 0)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion:             tls.VersionTLS13,
		Certificates:           []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
		ClientAuth:             tls.RequireAnyClientCert,
		InsecureSkipVerify:     true, // VerifyConnection does it
		SessionTicketsDisabled: true,
		VerifyConnection: func(s tls.ConnectionState) error {
			if len(s.PeerCertificates) == 1 {
				if pub, ok := s.PeerCertificates[0].PublicKey.(ed25519.PublicKey); ok && pub.Equal(peer) {
					return nil
				}
			}
			return errors.New("not the peer of this rental")
		},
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

// Serve hands each of the owner's connections to serve, until ln closes.
func (c Config) Serve(ln net.Listener, serve func(io.ReadWriteCloser)) error {
	config, err := keyed(c.Key, c.Owner)
	if err != nil {
		return err
	}
	slots := make(chan struct{}, maxConns)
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
		select {
		case slots <- struct{}{}:
		default:
			conn.Close()
			continue
		}
		go func() {
			defer func() { <-slots }()
			defer conn.Close()
			ctx, cancel := context.WithTimeout(context.Background(), handshakeWait)
			defer cancel()
			t := tls.Server(conn, config)
			if t.HandshakeContext(ctx) == nil {
				serve(t)
			}
		}()
	}
}
