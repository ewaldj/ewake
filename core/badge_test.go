package core

import (
	"image"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestOnline(t *testing.T) {
	s, err := NewService(filepath.Join(t.TempDir(), "hosts.json"))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, m := range []string{"00:11:22:33:44:01", "00:11:22:33:44:02", "00:11:22:33:44:03"} {
		h, err := s.SaveHost(Host{Name: m, MAC: m})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, h.ID)
	}
	s.set(Status{Key: ids[0], State: "online"})
	s.set(Status{Key: ids[1], State: "online"})
	s.set(Status{Key: ids[2], State: "offline"})
	s.set(Status{Key: "from-a-mac-list", State: "online"}) // not a saved host
	if n := Online(s); n != 2 {
		t.Fatalf("online = %d, want 2", n)
	}
	s.set(Status{Key: ids[1], State: "stopping"})
	if n := Online(s); n != 1 {
		t.Fatalf("after shutdown: online = %d, want 1", n)
	}
	if err := s.DeleteHosts(ids[:1]); err != nil {
		t.Fatal(err)
	}
	if n := Online(s); n != 0 {
		t.Fatalf("after delete: online = %d, want 0", n)
	}
}

func TestBadgeImage(t *testing.T) {
	sheet := image.NewNRGBA(image.Rect(0, 0, 5*50, 4*50))
	for row, size := range []int{16, 20, 24, 32, 48} {
		for col, n := range []int{1, 8, 25, 99, 100} {
			img := BadgeImage(n, size)
			if img.NRGBAAt(0, 0).A > 100 {
				t.Errorf("%d at %d px: corner is not transparent", n, size)
			}
			white := 0
			for i := 0; i < len(img.Pix); i += 4 {
				if img.Pix[i+1] == 255 {
					white++
				}
			}
			if white < size {
				t.Errorf("%d at %d px: number is missing", n, size)
			}
			if row < 4 {
				draw.Draw(sheet, image.Rect(col*50, row*50, col*50+size, row*50+size), img, image.Point{}, draw.Src)
			}
		}
	}
	if p := os.Getenv("EWAKE_BADGE_PNG"); p != "" { // to look at the result
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		png.Encode(f, sheet)
	}
}
