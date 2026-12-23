// Draws the ewake icon (same paw, colours and corners as eping) and writes
// PNG, ICO, SVG and the Windows resources (.syso). Run build/icon/build.sh.
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"math"
	"os"
	"strings"
)

var bg, fg = color.NRGBA{0x4A, 0x3B, 0x34, 255}, color.NRGBA{0xF3, 0xE9, 0xDC, 255}

// Paw on a 24x24 grid, identical to the eping paw
var paw = [][4]float64{{12, 16.5, 5.4, 4.3}, {5.2, 10.5, 2.5, 3.1}, {18.8, 10.5, 2.5, 3.1}, {8.9, 5.6, 2.4, 3.1}, {15.1, 5.6, 2.4, 3.1}}

// Lettering as shapes, so no font is needed. Even-odd rule per letter; the
// origin of each letter is (x, textTop).
const textTop = 722.0

type ring [][2]float64

var glyphE = []ring{{{0, 0}, {100, 0}, {100, 30}, {37, 30}, {37, 61}, {94, 61}, {94, 91}, {37, 91}, {37, 125}, {100, 125}, {100, 155}, {0, 155}}}

var word = []struct {
	x     float64
	rings []ring
}{
	{143.5, glyphE},
	{261.5, []ring{{{0, 0}, {36, 0}, {59, 111}, {82, 0}, {116, 0}, {139, 111}, {162, 0}, {198, 0}, {164, 155}, {124, 155}, {99, 42}, {74, 155}, {34, 155}}}},
	{461.5, []ring{{{0, 155}, {56, 0}, {96, 0}, {152, 155}, {113, 155}, {103, 126}, {49, 126}, {39, 155}}, {{59, 97}, {93, 97}, {76, 47}}}},
	{626.5, []ring{{{0, 0}, {37, 0}, {37, 56}, {92, 0}, {136, 0}, {64, 72}, {141, 155}, {94, 155}, {37, 92}, {37, 155}, {0, 155}}}},
	{780.5, glyphE},
}

func inWord(x, y float64) bool {
	in := false
	for _, g := range word {
		for _, r := range g.rings {
			in = in != inPoly(r, x-g.x, y-textTop)
		}
	}
	return in
}

func inPoly(p [][2]float64, x, y float64) bool {
	in := false
	for i, j := 0, len(p)-1; i < len(p); j, i = i, i+1 {
		if (p[i][1] > y) != (p[j][1] > y) && x < (p[j][0]-p[i][0])*(y-p[i][1])/(p[j][1]-p[i][1])+p[i][0] {
			in = !in
		}
	}
	return in
}
func inEllipse(x, y, cx, cy, rx, ry float64) bool {
	a, b := (x-cx)/rx, (y-cy)/ry
	return a*a+b*b <= 1
}

func layout(text bool) (k, left, top float64) {
	if text {
		return 27, 512 - 12*27, 120
	}
	return 38, 512 - 12*38, (1024-18.3*38)/2 - 2.5*38 // small: larger paw only
}

func render(n int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, n, n))
	ss := max(3, 1536/n)
	text := n >= 32
	k, left, top := layout(text)
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			var nb, nf int
			for i := 0; i < ss*ss; i++ {
				px := (float64(x) + (float64(i%ss)+.5)/float64(ss)) * 1024 / float64(n)
				py := (float64(y) + (float64(i/ss)+.5)/float64(ss)) * 1024 / float64(n)
				if math.Hypot(math.Max(math.Abs(px-512)-512+225, 0), math.Max(math.Abs(py-512)-512+225, 0)) > 225 {
					continue
				}
				nb++
				hit := false
				for _, e := range paw {
					hit = hit || inEllipse(px, py, left+e[0]*k, top+e[1]*k, e[2]*k, e[3]*k)
				}
				hit = hit || text && inWord(px, py)
				if hit {
					nf++
				}
			}
			if nb == 0 {
				continue
			}
			mix := func(a, b uint8) uint8 {
				return uint8(math.Round(float64(a) + (float64(b)-float64(a))*float64(nf)/float64(nb)))
			}
			img.SetNRGBA(x, y, color.NRGBA{mix(bg.R, fg.R), mix(bg.G, fg.G), mix(bg.B, fg.B), uint8(255 * nb / (ss * ss))})
		}
	}
	return img
}

func svg() string {
	var b strings.Builder
	k, left, top := layout(true)
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1024 1024" width="256" height="256">` + "\n<!-- ewake icon: paw + EWAKE, same design as eping -->\n")
	b.WriteString(`<rect width="1024" height="1024" rx="225" ry="225" fill="#4A3B34"/>` + "\n" + `<g fill="#F3E9DC">` + "\n")
	for _, e := range paw {
		fmt.Fprintf(&b, "  <ellipse cx=\"%.1f\" cy=\"%.1f\" rx=\"%.1f\" ry=\"%.1f\"/>\n", left+e[0]*k, top+e[1]*k, e[2]*k, e[3]*k)
	}
	for _, g := range word {
		b.WriteString(`  <path fill-rule="evenodd" d="`)
		for _, r := range g.rings {
			for i, q := range r {
				fmt.Fprintf(&b, "%c%g %g", "ML"[min(i, 1)], q[0]+g.x, q[1]+textTop)
			}
			b.WriteString("z")
		}
		b.WriteString("\"/>\n")
	}
	b.WriteString("</g>\n</svg>\n")
	return b.String()
}

func pack(v ...any) []byte {
	var b bytes.Buffer
	for _, x := range v {
		if err := binary.Write(&b, binary.LittleEndian, x); err != nil {
			log.Fatal(err)
		}
	}
	return b.Bytes()
}

func pngBytes(m image.Image) []byte {
	var b bytes.Buffer
	if err := png.Encode(&b, m); err != nil {
		log.Fatal(err)
	}
	return b.Bytes()
}

func dib(m *image.NRGBA) []byte {
	n := m.Rect.Dx()
	b := pack(uint32(40), int32(n), int32(2*n), uint16(1), uint16(32), uint32(0), uint32(4*n*n), int32(0), int32(0), uint32(0), uint32(0))
	for y := n - 1; y >= 0; y-- {
		for x := 0; x < n; x++ {
			c := m.NRGBAAt(x, y)
			b = append(b, c.B, c.G, c.R, c.A)
		}
	}
	return append(b, make([]byte, (n+31)/32*4*n)...)
}

const manifest = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <assemblyIdentity type="win32" name="cc.jeitler.ewake" version="1.7.0.0"/>
  <dependency><dependentAssembly><assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0" processorArchitecture="*" publicKeyToken="6595b64144ccf1df" language="*"/></dependentAssembly></dependency>
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1"><application><supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/></application></compatibility>
  <application xmlns="urn:schemas-microsoft-com:asm.v3"><windowsSettings>
    <dpiAware xmlns="http://schemas.microsoft.com/SMI/2005/WindowsSettings">true/pm</dpiAware>
    <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">PerMonitorV2, PerMonitor</dpiAwareness>
  </windowsSettings></application>
</assembly>
`

type leaf struct {
	typ, id uint32
	data    []byte
}

// syso builds a COFF object file with one .rsrc section; leaves must be
// sorted by type and ID.
func syso(leaves []leaf, machine, reloc uint16) []byte {
	var types []uint32
	count := map[uint32]int{}
	for _, l := range leaves {
		if count[l.typ] == 0 {
			types = append(types, l.typ)
		}
		count[l.typ]++
	}
	dir := func(n int) int { return 16 + 8*n }
	cur := dir(len(types))
	typeOff := map[uint32]int{}
	for _, t := range types {
		typeOff[t] = cur
		cur += dir(count[t])
	}
	idBase := cur
	entBase := idBase + len(leaves)*dir(1)
	pos := entBase + len(leaves)*16
	dataOff := make([]int, len(leaves))
	for i, l := range leaves {
		dataOff[i] = pos
		pos += (len(l.data) + 3) &^ 3
	}
	sec := make([]byte, pos)
	put := func(off int, v ...any) { copy(sec[off:], pack(v...)) }
	head := func(off, n int) { put(off, uint32(0), uint32(0), uint16(0), uint16(0), uint16(0), uint16(n)) }
	const sub = 0x80000000
	head(0, len(types))
	for i, t := range types {
		put(16+8*i, t, uint32(typeOff[t])|sub)
		head(typeOff[t], count[t])
	}
	used := map[uint32]int{}
	var rel []byte
	for i, l := range leaves {
		idOff, ent := idBase+i*dir(1), entBase+16*i
		put(typeOff[l.typ]+16+8*used[l.typ], l.id, uint32(idOff)|sub)
		used[l.typ]++
		head(idOff, 1)
		put(idOff+16, uint32(0x409), uint32(ent))
		put(ent, uint32(dataOff[i]), uint32(len(l.data)), uint32(0), uint32(0))
		copy(sec[dataOff[i]:], l.data)
		rel = append(rel, pack(uint32(ent), uint32(0), reloc)...)
	}
	name := [8]byte{'.', 'r', 's', 'r', 'c'}
	raw := 60
	out := pack(machine, uint16(1), uint32(0), uint32(raw+len(sec)+len(rel)), uint32(1), uint16(0), uint16(0))
	out = append(out, pack(name, uint32(0), uint32(0), uint32(len(sec)), uint32(raw), uint32(raw+len(sec)), uint32(0), uint16(len(leaves)), uint16(0), uint32(0x40000040))...)
	out = append(append(out, sec...), rel...)
	return append(out, pack(name, uint32(0), int16(1), uint16(0), uint8(3), uint8(0), uint32(4))...)
}

func write(path string, b []byte) {
	if err := os.WriteFile(path, b, 0o644); err != nil {
		log.Fatal(err)
	}
}

func main() {
	set := "build/icon/ewake.iconset"
	if err := os.MkdirAll(set, 0o755); err != nil {
		log.Fatal(err)
	}
	for _, s := range []int{16, 32, 128, 256, 512} {
		write(fmt.Sprintf("%s/icon_%dx%d.png", set, s, s), pngBytes(render(s)))
		write(fmt.Sprintf("%s/icon_%dx%d@2x.png", set, s, s), pngBytes(render(2*s)))
	}
	write("build/icon/ewake-logo.svg", []byte(svg()))
	write("build/icon/ewake-logo.png", pngBytes(render(256)))

	sizes := []int{16, 24, 32, 48, 64, 256}
	ico, grp := pack(uint16(0), uint16(1), uint16(len(sizes))), pack(uint16(0), uint16(1), uint16(len(sizes)))
	off := 6 + 16*len(sizes)
	var all []byte
	var leaves []leaf
	for i, s := range sizes {
		m := render(s)
		d := dib(m)
		if s == 256 {
			d = pngBytes(m)
		}
		e := pack(uint8(s%256), uint8(s%256), uint8(0), uint8(0), uint16(1), uint16(32), uint32(len(d)))
		ico = append(append(ico, e...), pack(uint32(off+len(all)))...)
		grp = append(append(grp, e...), pack(uint16(i+1))...)
		all = append(all, d...)
		leaves = append(leaves, leaf{3, uint32(i + 1), d})
	}
	write("build/icon/ewake.ico", append(ico, all...))
	leaves = append(leaves, leaf{14, 3, grp}, leaf{24, 1, []byte(manifest)}) // Wails expects icon ID 3
	write("rsrc_windows_amd64.syso", syso(leaves, 0x8664, 3))
	write("rsrc_windows_arm64.syso", syso(leaves, 0xAA64, 2))
}
