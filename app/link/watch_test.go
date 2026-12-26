package link

import (
	"context"
	"testing"
	"time"
)

func TestTheLightProbesOnceWhileItsAnswerIsFresh(t *testing.T) {
	probes := 0
	w := &Watch{Peer: "peer", TTL: time.Hour, Key: func() string { return "k" },
		Probe: func(context.Context) (string, string, string) { probes++; return ConnOK, "v1", "too old" }}
	if conn, _ := w.Seed(); conn != "" {
		t.Errorf("a cold light seeds %q", conn)
	}
	for range 3 {
		if conn, version := w.Status(context.Background()); conn != ConnOK || version != "v1" {
			t.Fatalf("status = %s %s", conn, version)
		}
	}
	if probes != 1 || w.Mismatch() != "too old" {
		t.Errorf("probes = %d, mismatch %q", probes, w.Mismatch())
	}
	w.Forget()
	w.Status(context.Background())
	if probes != 2 {
		t.Errorf("a forgotten answer was served again: %d probes", probes)
	}
}

func TestAnAnswerAboutAnOldLinkIsProbedAgain(t *testing.T) {
	key := "old"
	var probes int
	w := &Watch{TTL: time.Hour, Key: func() string { return key }, Probe: func(context.Context) (string, string, string) {
		probes++
		if probes == 1 {
			key = "new"
			return ConnDown, "", ""
		}
		return ConnOK, "v2", ""
	}}
	if conn, version := w.Status(context.Background()); conn != ConnOK || version != "v2" || probes != 2 {
		t.Errorf("status = %s %s after %d probes; want the new link's", conn, version, probes)
	}
}
