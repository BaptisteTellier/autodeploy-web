package config

import (
	"crypto/rand"
	"fmt"
)

// GenerateMAC returns a random upper-case MAC address in the VMware manual
// range 00:50:56:00:00:00 to 00:50:56:3F:FF:FF.
func GenerateMAC() string {
	b := make([]byte, 3)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("config: crypto/rand failed: %v", err))
	}
	b[0] &= 0x3F
	return fmt.Sprintf("00:50:56:%02X:%02X:%02X", b[0], b[1], b[2])
}
