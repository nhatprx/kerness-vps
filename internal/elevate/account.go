// Package elevate gets administrator rights for a program that was started without them, and knows the accounts that
// belong to them.
package elevate

import (
	"crypto/sha1"
	"encoding/binary"
	"fmt"
	"strings"
	"unicode/utf16"
)

// ServiceSID is the identity of the account that Windows makes for a service. It comes from the name alone, so it is also
// known when the service is gone and Windows does not find the account any more.
func ServiceSID(service string) string {
	var name []byte
	for _, unit := range utf16.Encode([]rune(strings.ToUpper(service))) {
		name = binary.LittleEndian.AppendUint16(name, unit)
	}
	sum := sha1.Sum(name) // Windows chose it. Nothing here depends on it being hard to forge
	sid := "S-1-5-80"
	for i := 0; i < len(sum); i += 4 {
		sid += fmt.Sprintf("-%d", binary.LittleEndian.Uint32(sum[i:]))
	}
	return sid
}
