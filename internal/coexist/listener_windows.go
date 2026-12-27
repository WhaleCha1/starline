//go:build windows

package coexist

import (
	"encoding/binary"
	"net"
	"unsafe"

	"golang.org/x/sys/windows"
)

var getExtendedTCPTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

// An owned listener on one stack must not hide a foreign listener on the other.
func managedListener(port, pid int) bool {
	found := false
	for _, family := range []uintptr{windows.AF_INET, windows.AF_INET6} {
		table := listenerTable(family)
		if len(table) < 4 {
			return false
		}
		// MIB_TCPROW_OWNER_PID and MIB_TCP6ROW_OWNER_PID have different
		// layouts. The port is in network order, the count and PID are native.
		stride, ipOffset, ipSize, portOffset := 24, 4, 4, 8
		if family == windows.AF_INET6 {
			stride, ipOffset, ipSize, portOffset = 56, 0, 16, 20
		}
		count := binary.LittleEndian.Uint32(table)
		rows := table[4:]
		if count > uint32(len(rows)/stride) {
			return false
		}
		for i := uint32(0); i < count; i++ {
			row := rows[:stride]
			rows = rows[stride:]
			if int(binary.BigEndian.Uint16(row[portOffset:])) != port {
				continue
			}
			ip := net.IP(row[ipOffset : ipOffset+ipSize])
			if !ip.IsUnspecified() && !ip.Equal(net.IPv4(127, 0, 0, 1)) && !ip.Equal(net.IPv6loopback) {
				continue
			}
			if int(binary.LittleEndian.Uint32(row[stride-4:])) != pid {
				return false
			}
			found = true
		}
	}
	return found
}

func listenerTable(family uintptr) []byte {
	const tcpTableOwnerPIDListener = 3
	size := uint32(4096)
	for attempt := 0; attempt < 3; attempt++ {
		buf := make([]byte, size)
		status, _, _ := getExtendedTCPTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, family, tcpTableOwnerPIDListener, 0)
		if status == 0 {
			return buf
		}
		if status != uintptr(windows.ERROR_INSUFFICIENT_BUFFER) || size == 0 {
			return nil
		}
	}
	return nil
}
