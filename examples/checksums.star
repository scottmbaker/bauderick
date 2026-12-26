# Helpers for binary protocols: hex text, checksums and framing. This one
# needs no device.

def frame(address, payload):
    """STX, address, length, payload, CRC-16 high byte first, ETX."""
    body = [address, len(payload)] + list(payload.elems())
    crc = crc16(body)
    return [0x02] + body + [crc >> 8, crc & 0xFF, 0x03]

def check(data):
    """Verify and take apart what frame() made."""
    body, crc = data[1:-3], data[-3] << 8 | data[-2]
    if crc16(body) != crc:
        fail("bad CRC")
    return body[0], body[2:]

payload = unhex("DE AD BE EF")
packet = frame(0x10, payload)
print("payload     ", hex(payload))
print("packet      ", hex(packet))
print("checks out  ", check(packet) == (0x10, list(payload.elems())))
print("sum mod 256 ", "0x%x" % checksum(payload))
print("CRC-32      ", "0x%x" % crc32(payload))
print("CRC-16/CCITT", "0x%x" % crc16("123456789", init=0xFFFF), "(0x29b1 is right)")

# To send it:  term.send_bytes(packet)
