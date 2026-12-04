package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

func lanAdapters() map[int]lanAdapter {
	var size uint32 = 15000
	for {
		buffer := make([]byte, size)
		first := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buffer[0]))
		err := windows.GetAdaptersAddresses(windows.AF_INET, windows.GAA_FLAG_INCLUDE_GATEWAYS, 0, first, &size)
		if err == windows.ERROR_BUFFER_OVERFLOW && size > uint32(len(buffer)) {
			continue
		}
		if err != nil {
			return nil
		}
		adapters := make(map[int]lanAdapter)
		for current := first; current != nil; current = current.Next {
			adapter := lanAdapter{gateway: current.FirstGatewayAddress != nil}
			switch current.IfType {
			case windows.IF_TYPE_IEEE80211:
				adapter.kind = "wifi"
			case windows.IF_TYPE_ETHERNET_CSMACD:
				adapter.kind = "ethernet"
			}
			adapters[int(current.IfIndex)] = adapter
		}
		return adapters
	}
}
