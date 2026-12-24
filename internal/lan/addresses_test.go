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

func TestReachableAddressComesFirst(t *testing.T) {
	var addresses []Address
	for _, tc := range []struct {
		name, cidr string
		adapter    lanAdapter
	}{
		{"Unplugged", "169.254.1.1/16", lanAdapter{kind: "ethernet", gateway: true}},
		{"Hotspot", "192.0.2.1/24", lanAdapter{kind: "wifi"}},
		{"Virtual switch", "192.0.2.65/26", lanAdapter{kind: "ethernet"}},
		{"VPN", "203.0.113.1/24", lanAdapter{gateway: true}},
		{"Office", "198.51.100.2/24", lanAdapter{kind: "ethernet", gateway: true}},
		{"Wi-Fi", "198.51.100.3/24", lanAdapter{kind: "wifi", gateway: true}},
	} {
		ip, subnet, err := net.ParseCIDR(tc.cidr)
		if err != nil {
			t.Fatal(err)
		}
		addresses = append(addresses, adapterAddresses(tc.name, tc.adapter, []net.Addr{&net.IPNet{IP: ip, Mask: subnet.Mask}})...)
	}
	sortAddresses(addresses)
	for i, want := range []string{"Wi-Fi", "Office", "Hotspot", "Virtual switch", "VPN", "Unplugged"} {
		if got := addresses[i]; got.Adapter != want || got.Recommended != (i < 2) {
			t.Errorf("address %d is %+v, want %s", i, got, want)
		}
	}
}
