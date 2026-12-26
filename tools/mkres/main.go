// Command mkres writes the Windows resources of the program (the application
// manifest and icon) as COFF objects that "go build" links in by itself.
//
//	go run ./tools/mkres ./cmd/bauderick
//
// It is only needed again when the manifest or icon changes. The second
// argument, if given, is a PNG file that receives a preview of the icon.
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"

	"bauderick/internal/appinfo"
)

// The version in the manifest is part of the program's identity to Windows and
// stays as it is; the version of the program is in the VERSION file.
const manifest = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <assemblyIdentity type="win32" name="` + appinfo.Name + `" version="1.0.0.0" processorArchitecture="*"/>
  <dependency><dependentAssembly>
    <assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0" processorArchitecture="*" publicKeyToken="6595b64144ccf1df" language="*"/>
  </dependentAssembly></dependency>
  <trustInfo xmlns="urn:schemas-microsoft-com:asm.v3"><security><requestedPrivileges>
    <requestedExecutionLevel level="asInvoker" uiAccess="false"/>
  </requestedPrivileges></security></trustInfo>
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1"><application>
    <supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/>
  </application></compatibility>
  <application xmlns="urn:schemas-microsoft-com:asm.v3"><windowsSettings>
    <dpiAware xmlns="http://schemas.microsoft.com/SMI/2005/WindowsSettings">true/pm</dpiAware>
    <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">PerMonitorV2, PerMonitor</dpiAwareness>
    <longPathAware xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">true</longPathAware>
  </windowsSettings></application>
</assembly>
`

// Resource types.
const (
	rtIcon      = 3
	rtGroupIcon = 14
	rtManifest  = 24
)

type resource struct {
	typ, id uint32
	data    []byte
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: mkres outdir [preview.png]")
		os.Exit(2)
	}
	for name, data := range objects() {
		check(os.WriteFile(filepath.Join(os.Args[1], name), data, 0o644))
	}
	if len(os.Args) > 2 {
		f, err := os.Create(os.Args[2])
		check(err)
		check(png.Encode(f, drawIcon(256)))
		check(f.Close())
	}
}

// objects returns the contents of the object files by file name.
func objects() map[string][]byte {
	var res []resource // sorted by type, then id, as the directory must be
	var group bytes.Buffer
	sizes := []int{16, 20, 24, 32, 40, 48, 64, 256}
	put(&group, uint16(0), uint16(1), uint16(len(sizes)))
	for i, n := range sizes {
		img := drawIcon(n)
		var data []byte
		if n >= 256 {
			var b bytes.Buffer
			check(png.Encode(&b, img))
			data = b.Bytes()
		} else {
			data = iconDIB(img)
		}
		res = append(res, resource{rtIcon, uint32(i + 1), data})
		// a width of 256 is written as 0
		put(&group, byte(n), byte(n), byte(0), byte(0), uint16(1), uint16(32), uint32(len(data)), uint16(i+1))
	}
	res = append(res, resource{rtGroupIcon, 1, group.Bytes()}, resource{rtManifest, 1, []byte(manifest)})
	files := map[string][]byte{}
	for _, a := range []struct {
		name    string
		machine uint16
		reloc   uint16 // the "address relative to the image base" relocation
	}{{"amd64", 0x8664, 3}, {"arm64", 0xaa64, 2}} {
		files["rsrc_windows_"+a.name+".syso"] = coff(a.machine, a.reloc, section(res))
	}
	return files
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "mkres:", err)
		os.Exit(1)
	}
}

func put(b *bytes.Buffer, vs ...any) {
	for _, v := range vs {
		check(binary.Write(b, binary.LittleEndian, v))
	}
}

type rsrc struct {
	data   []byte
	relocs []uint32 // offsets of the fields that hold an address in the section
}

// section lays out the three-level resource directory (type, id, language)
// followed by the data.
func section(res []resource) rsrc {
	var types []uint32
	byType := map[uint32][]resource{}
	for _, r := range res {
		if byType[r.typ] == nil {
			types = append(types, r.typ)
		}
		byType[r.typ] = append(byType[r.typ], r)
	}
	const dirSize, entSize, dataEnt = 16, 8, 16
	idDirs := uint32(dirSize + entSize*len(types))
	langDirs := idDirs
	for _, t := range types {
		langDirs += uint32(dirSize + entSize*len(byType[t]))
	}
	entries := langDirs + uint32(len(res)*(dirSize+entSize))
	blob := entries + uint32(len(res)*dataEnt)

	var b, tail bytes.Buffer
	dir := func(n int) { put(&b, uint32(0), uint32(0), uint32(0), uint16(0), uint16(n)) }
	const sub = 0x80000000 // the entry points at another directory
	dir(len(types))
	at := idDirs
	for _, t := range types {
		put(&b, t, at|sub)
		at += uint32(dirSize + entSize*len(byType[t]))
	}
	at = langDirs
	for _, t := range types {
		dir(len(byType[t]))
		for _, r := range byType[t] {
			put(&b, r.id, at|sub)
			at += dirSize + entSize
		}
	}
	for i := range res {
		dir(1)
		put(&b, uint32(0x409), entries+uint32(i*dataEnt)) // the language: US English
	}
	var out rsrc
	for _, r := range res {
		out.relocs = append(out.relocs, uint32(b.Len()))
		put(&b, blob+uint32(tail.Len()), uint32(len(r.data)), uint32(0), uint32(0))
		tail.Write(r.data)
		for tail.Len()%8 != 0 {
			tail.WriteByte(0)
		}
	}
	b.Write(tail.Bytes())
	out.data = b.Bytes()
	return out
}

// coff wraps the section in an object file: the file header, one section
// header, the data, its relocations, and a symbol table whose one entry is the
// section itself, which the relocations refer to.
func coff(machine, relocType uint16, s rsrc) []byte {
	const initialisedData, readable = 0x40, 0x40000000 // section flags
	var b bytes.Buffer
	raw := uint32(20 + 40) // the sizes of the two headers
	rel := raw + uint32(len(s.data))
	sym := rel + uint32(10*len(s.relocs))
	put(&b, machine, uint16(1), uint32(0), sym, uint32(1), uint16(0), uint16(0))
	name := [8]byte{'.', 'r', 's', 'r', 'c'}
	put(&b, name, uint32(0), uint32(0), uint32(len(s.data)), raw, rel, uint32(0), uint16(len(s.relocs)), uint16(0), uint32(initialisedData|readable))
	b.Write(s.data)
	for _, r := range s.relocs {
		put(&b, r, uint32(0), relocType)
	}
	put(&b, name, uint32(0), uint16(1), uint16(0), byte(3), byte(0))
	put(&b, uint32(4)) // empty string table
	return b.Bytes()
}

// iconDIB is the bitmap form of an icon image: colour rows bottom up, then
// a mask, which the alpha channel makes redundant.
func iconDIB(img *image.NRGBA) []byte {
	n := img.Rect.Dx()
	var b bytes.Buffer
	put(&b, uint32(40), int32(n), int32(n*2), uint16(1), uint16(32), uint32(0), uint32(0), int32(0), int32(0), uint32(0), uint32(0))
	for y := n - 1; y >= 0; y-- {
		for x := 0; x < n; x++ {
			c := img.NRGBAAt(x, y)
			b.Write([]byte{c.B, c.G, c.R, c.A})
		}
	}
	b.Write(make([]byte, (n+31)/32*4*n))
	return b.Bytes()
}

// drawIcon paints a dark rounded screen with a prompt and a strip of
// colour, sampling each pixel 8x8 times.
func drawIcon(n int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, n, n))
	const ss = 8
	for py := 0; py < n; py++ {
		for px := 0; px < n; px++ {
			var r, g, b, a float64
			for i := 0; i < ss*ss; i++ {
				x := (float64(px) + (float64(i%ss)+0.5)/ss) / float64(n)
				y := (float64(py) + (float64(i/ss)+0.5)/ss) / float64(n)
				if c, in := iconAt(x, y); in {
					r, g, b, a = r+c[0], g+c[1], b+c[2], a+1
				}
			}
			if a > 0 {
				img.SetNRGBA(px, py, color.NRGBA{uint8(r / a), uint8(g / a), uint8(b / a), uint8(a * 255 / (ss * ss))})
			}
		}
	}
	return img
}

func iconAt(x, y float64) ([3]float64, bool) {
	// signed distance to a rounded box, and distance to a line segment
	box := func(x0, y0, x1, y1, r float64) float64 {
		dx := math.Abs(x-(x0+x1)/2) - (x1-x0)/2 + r
		dy := math.Abs(y-(y0+y1)/2) - (y1-y0)/2 + r
		return math.Hypot(math.Max(dx, 0), math.Max(dy, 0)) + math.Min(math.Max(dx, dy), 0) - r
	}
	seg := func(x0, y0, x1, y1 float64) float64 {
		t := ((x-x0)*(x1-x0) + (y-y0)*(y1-y0)) / ((x1-x0)*(x1-x0) + (y1-y0)*(y1-y0))
		t = math.Max(0, math.Min(1, t))
		return math.Hypot(x-x0-t*(x1-x0), y-y0-t*(y1-y0))
	}
	edge := box(0.02, 0.06, 0.98, 0.94, 0.14)
	switch {
	case edge > 0:
		return [3]float64{}, false
	case edge > -0.055:
		return [3]float64{0x5b, 0x74, 0x8c}, true
	case math.Min(seg(0.22, 0.28, 0.42, 0.46), seg(0.42, 0.46, 0.22, 0.64)) < 0.055:
		return [3]float64{0x3d, 0xe0, 0x7a}, true
	case x > 0.5 && x < 0.78 && y > 0.58 && y < 0.68:
		return [3]float64{0xf2, 0xf2, 0xf2}, true
	case x > 0.14 && x < 0.86 && y > 0.76 && y < 0.84:
		bands := [][3]float64{{0xe7, 0x48, 0x56}, {0xf5, 0xc2, 0x11}, {0x3b, 0x8e, 0xff}}
		return bands[min(int((x-0.14)/0.24), 2)], true
	}
	return [3]float64{0x12, 0x1a, 0x24}, true
}
