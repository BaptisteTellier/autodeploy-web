package server

import "testing"

func TestOutputDisplayLabel(t *testing.T) {
	outs := []outputSummary{
		{JobID: "115ca009-0941", Appliance: "VSA", Hostname: "vsa-01", Network: "10.0.0.5"},
		{JobID: "22222222-bbbb", Appliance: "VIA", Hostname: "", Network: "DHCP"},
	}
	cases := map[string]string{
		"115ca009-0941": "VSA - vsa-01 - 10.0.0.5",
		"22222222-bbbb": "VIA - DHCP",
		"ffffffff-cccc": "ffffffff",
		"":              "",
	}
	for id, want := range cases {
		if got := outputDisplayLabel(outs, id); got != want {
			t.Errorf("outputDisplayLabel(%q) = %q, want %q", id, got, want)
		}
	}
}
