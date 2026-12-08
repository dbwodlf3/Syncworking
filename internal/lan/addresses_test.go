package lan

import (
	"net"
	"testing"
)

func TestIsPeerIPv4(t *testing.T) {
	ip, subnet, err := net.ParseCIDR("192.0.2.8/24")
	if err != nil {
		t.Fatal(err)
	}
	local := []Address{{IP: ip.String(), subnet: subnet}, {IP: "169.254.1.1"}}
	for _, tc := range []struct {
		host string
		want bool
	}{
		{"192.0.2.9", true}, {net.IPv4(10, 0, 0, 1).String(), true}, {"169.254.1.2", true},
		{"192.0.2.8", false}, {"169.254.1.1", false}, {"198.51.100.1", false},
		{"127.0.0.1", false}, {"0.0.0.0", false}, {"224.0.0.1", false}, {"::1", false}, {"", false},
	} {
		if got := IsPeerIPv4(tc.host, local); got != tc.want {
			t.Errorf("IsPeerIPv4(%q) = %v, want %v", tc.host, got, tc.want)
		}
	}
}
