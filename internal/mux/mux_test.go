package mux

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"testing"
	"time"
)

func within(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("stuck:", what)
	}
}

func TestStreams(t *testing.T) {
	a, b := net.Pipe()
	closed := make(chan struct{}, 2)
	served := make(chan error, 1)
	go func() {
		served <- Serve(b, func(st *Stream) {
			kind := make([]byte, 1)
			if _, err := io.ReadFull(st, kind); err != nil {
				return
			}
			switch kind[0] {
			case 'e': // echo, then finish
				_, _ = io.Copy(st, st)
				_ = st.CloseWrite()
			case 's': // read nothing until the client goes
				<-st.Done()
				closed <- struct{}{}
			}
		})
	}()
	c := Client(a)
	open := func(kind string) *Stream {
		st, err := c.Open()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.Write([]byte(kind)); err != nil {
			t.Fatal(err)
		}
		return st
	}

	// One that nobody reads fills its window and holds up only itself.
	stuck := open("s")
	stuckErr := make(chan error, 1)
	go func() { _, err := stuck.Write(make([]byte, 2*window)); stuckErr <- err }()

	within(t, "echoes", func() {
		var wg sync.WaitGroup
		for range 8 {
			st := open("e")
			wg.Go(func() {
				want := make([]byte, 3*window+7)
				_, _ = rand.Read(want)
				go func() { _, _ = st.Write(want); _ = st.CloseWrite() }()
				if got, err := io.ReadAll(st); err != nil || !bytes.Equal(got, want) {
					t.Errorf("echo: %d bytes, %v", len(got), err)
				}
				st.Close()
			})
		}
		wg.Wait()
	})
	stuck.Close()
	within(t, "a closed stream", func() {
		<-closed
		if err := <-stuckErr; !errors.Is(err, ErrClosed) {
			t.Error(err)
		}
	})

	// The end of the pipe ends the streams.
	last := open("s")
	c.Close()
	within(t, "the end", func() {
		if _, err := last.Read(make([]byte, 1)); !errors.Is(err, ErrClosed) {
			t.Error(err)
		}
		if err := <-served; err != nil {
			t.Error(err)
		}
		<-c.Done()
	})
	if _, err := c.Open(); err == nil {
		t.Error("opened on a closed session")
	}
}

// Finishing during a write ends that stream only.
func TestCloseWriteDuringWrite(t *testing.T) {
	a, b := net.Pipe()
	go Serve(b, func(st *Stream) { _, _ = io.Copy(io.Discard, st) })
	c := Client(a)
	defer c.Close()
	within(t, "the streams", func() {
		for range 300 {
			st, err := c.Open()
			if err != nil {
				t.Error("the session ended")
				return
			}
			var wg sync.WaitGroup
			wg.Go(func() { _, _ = st.Write(make([]byte, 100)) })
			_ = st.CloseWrite()
			wg.Wait()
			st.Close()
		}
	})
}

// What came before a close is still read, and Serve waits for it.
func TestDataBeforeClose(t *testing.T) {
	a, b := net.Pipe()
	got := make(chan string, 1)
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = Serve(b, func(st *Stream) {
			<-st.Done()
			time.Sleep(50 * time.Millisecond)
			p := make([]byte, 10)
			n, _ := st.Read(p)
			_, err := st.Read(p)
			got <- string(p[:n]) + " " + err.Error()
		})
	}()
	c := Client(a)
	st, err := c.Open()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = st.Write([]byte("last"))
	c.Close()
	within(t, "the data", func() {
		<-served
		if len(got) == 0 {
			t.Error("Serve did not wait")
		}
		if s := <-got; s != "last "+ErrClosed.Error() {
			t.Error(s)
		}
	})
}

func TestReadDeadline(t *testing.T) {
	a, b := net.Pipe()
	go func() {
		_ = Serve(b, func(st *Stream) {
			p := make([]byte, 1)
			_, _ = st.Read(p)
			_, _ = st.Write([]byte("late"))
			_, _ = st.Read(p)
		})
	}()
	s := Client(a)
	defer s.Close()
	st, err := s.Open()
	if err != nil {
		t.Fatal(err)
	}
	p := make([]byte, 8)
	time.AfterFunc(20*time.Millisecond, func() { _ = st.SetReadDeadline(time.Now()) }) // while it reads
	if _, err := st.Read(p); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Error(err)
	}
	_ = st.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
	if _, err := st.Read(p); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Error(err)
	}
	_ = st.SetReadDeadline(time.Time{})
	_, _ = st.Write([]byte("x"))
	if n, err := st.Read(p); err != nil || string(p[:n]) != "late" {
		t.Errorf("%q %v", p[:n], err)
	}
}
