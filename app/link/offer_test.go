package link

import "testing"

func TestPeerCallbackURL(t *testing.T) {
	cases := []struct{ advertised, source, want string }{
		{"http://localhost:8081", "10.0.0.5", "http://10.0.0.5:8081"},
		{"http://peer:8081", "172.18.0.4", "http://172.18.0.4:8081"},
		{"https://localhost", "10.0.0.5", "https://10.0.0.5"},
		{"http://localhost:8081", "fe80::1", "http://[fe80::1]:8081"},
		{"https://localhost", "fe80::1", "https://[fe80::1]"},
		{"http://localhost:8081", "", "http://localhost:8081"},
		{"", "10.0.0.5", ""},
	}
	for _, c := range cases {
		if got := CallbackURL(c.advertised, c.source); got != c.want {
			t.Errorf("CallbackURL(%q, %q) = %q, want %q", c.advertised, c.source, got, c.want)
		}
	}
}

func TestOnlyAWorkersKeyNamesAWorker(t *testing.T) {
	if name, ok := Label("worker", Key("worker", "gpu-box")); !ok || name != "gpu-box" {
		t.Errorf("a worker's key: %q %v", name, ok)
	}
	if name, ok := Label("worker", "companion"); ok || name != "" {
		t.Errorf("another app: %q %v, want no worker", name, ok)
	}
	o := Offer{Labeled: true}
	o.App = "worker"
	if o.Paired() != "worker:worker" || o.Name() != "worker" {
		t.Errorf("a labeled offer without a label pairs as %q, named %q", o.Paired(), o.Name())
	}
	o.Label = "gpu-box"
	if o.Paired() != Key("worker", "gpu-box") {
		t.Errorf("a labeled offer pairs as %q", o.Paired())
	}
}
