package golzh

// CRC-16/ARC (polynomial 0x8005, reflected 0xA001, initial value 0),
// which is the checksum used by LHA for both file data and headers.

var crc16Table = func() (t [256]uint16) {
	for i := range t {
		c := uint16(i)
		for range 8 {
			if c&1 != 0 {
				c = c>>1 ^ 0xa001
			} else {
				c >>= 1
			}
		}
		t[i] = c
	}
	return
}()

// UpdateCRC16 returns the result of adding the bytes in p to crc,
// using the CRC-16 variant used by LHA archives.
func UpdateCRC16(crc uint16, p []byte) uint16 {
	for _, b := range p {
		crc = crc16Table[byte(crc)^b] ^ crc>>8
	}
	return crc
}

// ChecksumCRC16 returns the LHA CRC-16 checksum of data.
func ChecksumCRC16(data []byte) uint16 {
	return UpdateCRC16(0, data)
}

type crcWriter struct {
	crc  uint16
	size int64
}

func (c *crcWriter) update(p []byte) {
	c.crc = UpdateCRC16(c.crc, p)
	c.size += int64(len(p))
}
