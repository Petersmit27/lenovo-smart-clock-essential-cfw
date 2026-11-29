// Command rawwrite writes hex-encoded bytes to a file in a single write call.
//
// The SN3112 sysfs file reports 0 bytes written while applying the data, so tools
// that retry short writes (printf, dd, echo) loop forever on it.
package main

import (
	"encoding/hex"
	"fmt"
	"os"
	"syscall"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: rawwrite <path> <hex bytes>")
		os.Exit(2)
	}

	data, err := hex.DecodeString(os.Args[2])
	if err != nil {
		fmt.Fprintln(os.Stderr, "invalid hex:", err)
		os.Exit(2)
	}

	fd, err := syscall.Open(os.Args[1], syscall.O_WRONLY, 0)
	if err != nil {
		fmt.Fprintln(os.Stderr, "open:", err)
		os.Exit(1)
	}
	defer syscall.Close(fd)

	if _, err := syscall.Write(fd, data); err != nil {
		fmt.Fprintln(os.Stderr, "write:", err)
		os.Exit(1)
	}
}
