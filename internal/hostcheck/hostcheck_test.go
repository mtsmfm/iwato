package hostcheck

import (
	"testing"
	"time"
)

func TestRegisteredDomain(t *testing.T) {
	for host, want := range map[string]string{
		"api.example.co.uk": "example.co.uk",
		"x.github.io":       "github.io",
		"www.foo.com.bd":    "foo.com.bd",
	} {
		if got, public := RegisteredDomain(host); got != want || !public {
			t.Errorf("%s: %q %v, want %q", host, got, public, want)
		}
	}
	for _, host := range []string{"metadata.google.internal", "nas.lan", "localhost", "10.0.0.1"} {
		if got, public := RegisteredDomain(host); got != "" && public {
			t.Errorf("%s: public, %q", host, got)
		}
	}
}

func TestDOHVerdict(t *testing.T) {
	for in, want := range map[string]string{
		`{"Status":0,"Answer":[{"name":"x.top","type":1,"data":"0.0.0.0"}]}`:                       "blocked",
		`{"Status":0,"Answer":[{"type":5,"data":"a.example."},{"type":1,"data":"93.184.215.14"}]}`: "clean",
		`{"Status":3}`: "clean",
		`{"Status":2}`: "unknown",
		`{}`:           "unknown",
		`<html>`:       "unknown",
	} {
		if got := dohVerdict([]byte(in)); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

func TestRDAPRegistration(t *testing.T) {
	got, err := rdapRegistration([]byte(`{"events":[{"eventAction":"expiration","eventDate":"2030-01-01T00:00:00Z"},{"eventAction":"registration","eventDate":"2026-10-24T08:11:52.123Z"}]}`))
	if err != nil || !got.Equal(time.Date(2026, 10, 24, 8, 11, 52, 123e6, time.UTC)) {
		t.Fatal(got, err)
	}
	if got, err := rdapRegistration([]byte(`{"events":[{"eventAction":"registration","eventDate":"1997-09-15T04:00:00"}]}`)); err != nil || got.Year() != 1997 {
		t.Fatal(got, err)
	}
	if _, err := rdapRegistration([]byte(`{"events":[{"eventAction":"last changed","eventDate":"2026-01-01T00:00:00Z"}]}`)); err != ErrNoDate {
		t.Fatal("no registration event")
	}
	m, err := rdapBootstrap([]byte(`{"services":[[["com","net"],["http://x/","https://rdap.verisign.com/com/v1/"]],[["top"],["https://rdap.nic.top/"]]]}`))
	if err != nil || m["net"] != "https://rdap.verisign.com/com/v1/" || m["top"] != "https://rdap.nic.top/" {
		t.Fatal(m, err)
	}
}
