package xfer

// crc16Table is the lookup table for CRC-16/XMODEM: polynomial 0x1021, zero
// initial value, no reflection. All three protocols use this CRC.
var crc16Table = func() (t [256]uint16) {
	for i := range t {
		c := uint16(i) << 8
		for range 8 {
			if c&0x8000 != 0 {
				c = c<<1 ^ 0x1021
			} else {
				c <<= 1
			}
		}
		t[i] = c
	}
	return t
}()

// crc16 returns crc updated with the bytes of p. Start with zero.
func crc16(crc uint16, p []byte) uint16 {
	for _, b := range p {
		crc = crc<<8 ^ crc16Table[byte(crc>>8)^b]
	}
	return crc
}

// checksum8 is the arithmetic checksum of the original XMODEM.
func checksum8(p []byte) byte {
	var s byte
	for _, b := range p {
		s += b
	}
	return s
}
