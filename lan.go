package main

import (
	"net"
	"sort"
)

type LANAddress struct {
	IP          string `json:"ip"`
	Adapter     string `json:"adapter"`
	Kind        string `json:"kind"`
	LinkLocal   bool   `json:"linkLocal"`
	Recommended bool   `json:"recommended"`
}

type lanAdapter struct {
	kind    string
	gateway bool
}

func invitationAddresses() []LANAddress {
	interfaces, _ := net.Interfaces()
	adapters := lanAdapters()
	var addresses []LANAddress
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		adapter := adapters[iface.Index]
		for _, addr := range addrs {
			subnet, ok := addr.(*net.IPNet)
			if !ok || subnet.IP.To4() == nil {
				continue
			}
			local := subnet.IP.IsLinkLocalUnicast()
			if !local && !subnet.IP.IsGlobalUnicast() {
				continue
			}
			addresses = append(addresses, LANAddress{
				IP: subnet.IP.String(), Adapter: iface.Name, Kind: adapter.kind, LinkLocal: local,
				Recommended: !local && (adapter.kind == "wifi" || (adapter.kind == "ethernet" && adapter.gateway)),
			})
		}
	}
	sort.SliceStable(addresses, func(i, j int) bool { return lanPriority(addresses[i]) < lanPriority(addresses[j]) })
	return addresses
}

func lanPriority(address LANAddress) int {
	switch {
	case address.LinkLocal:
		return 3
	case address.Kind == "wifi":
		return 0
	case address.Recommended:
		return 1
	default:
		return 2
	}
}
