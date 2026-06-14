package bls

import (
	"testing"

	"github.com/tamnd/any-cli/kit"
)

// These tests are offline: they exercise the URI driver's pure string functions
// and the host wiring (mint, body, resolve), which need no network. The client's
// HTTP behaviour is covered in bls_test.go.

func TestDomainInfo(t *testing.T) {
	info := Domain{}.Info()
	if info.Scheme != "bls" {
		t.Errorf("Scheme = %q, want bls", info.Scheme)
	}
	if len(info.Hosts) == 0 || info.Hosts[0] != Host {
		t.Errorf("Hosts = %v, want [%s]", info.Hosts, Host)
	}
	if info.Identity.Binary != "bls" {
		t.Errorf("Identity.Binary = %q, want bls", info.Identity.Binary)
	}
}

func TestClassify(t *testing.T) {
	cases := []struct{ in, typ, id string }{
		{"LNS14000000", "series", "LNS14000000"},
		{"CUUR0000SA0", "series", "CUUR0000SA0"},
		{"https://api.bls.gov/publicAPI/v2/timeseries/data/CES0000000001", "series", "CES0000000001"},
	}
	for _, tc := range cases {
		typ, id, err := Domain{}.Classify(tc.in)
		if err != nil || typ != tc.typ || id != tc.id {
			t.Errorf("Classify(%q) = (%q, %q, %v), want (%q, %q, nil)",
				tc.in, typ, id, err, tc.typ, tc.id)
		}
	}
}

func TestLocate(t *testing.T) {
	got, err := Domain{}.Locate("series", "LNS14000000")
	want := "https://api.bls.gov/publicAPI/v2/timeseries/data/LNS14000000"
	if err != nil || got != want {
		t.Errorf("Locate = (%q, %v), want (%q, nil)", got, err, want)
	}
}

// TestHostWiring mounts the driver in a kit Host and checks the round trip.
func TestHostWiring(t *testing.T) {
	h, err := kit.Open()
	if err != nil {
		t.Fatal(err)
	}

	sd := &SeriesData{SeriesID: "LNS14000000", Data: []DataPoint{
		{Year: "2026", Period: "M05", PeriodName: "May", Value: "4.3"},
	}}
	u, err := h.Mint(sd)
	if err != nil {
		t.Fatalf("Mint: %v", err)
	}
	if want := "bls://series/LNS14000000"; u.String() != want {
		t.Errorf("Mint = %q, want %q", u.String(), want)
	}

	got, err := h.ResolveOn("bls", "CUUR0000SA0")
	if err != nil || got.String() != "bls://series/CUUR0000SA0" {
		t.Errorf("ResolveOn = (%q, %v), want bls://series/CUUR0000SA0", got.String(), err)
	}
}
