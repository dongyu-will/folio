package main

import (
	"encoding/binary"
	"math"
	"testing"
)

func TestRecognizeShapeBasics(t *testing.T) {
	line := []inkPoint{
		{X: 0, Y: 0, Pressure: 0.5},
		{X: 25, Y: 0.5, Pressure: 0.5},
		{X: 50, Y: -0.5, Pressure: 0.5},
		{X: 80, Y: 0, Pressure: 0.5},
	}
	if got := recognizeShape(line); len(got) != 2 {
		t.Fatalf("expected snapped 2-point line, got %d points", len(got))
	}

	rect := []inkPoint{
		{X: 0, Y: 0, Pressure: 0.4},
		{X: 100, Y: 0, Pressure: 0.4},
		{X: 100, Y: 80, Pressure: 0.4},
		{X: 0, Y: 80, Pressure: 0.4},
		{X: 1, Y: 1, Pressure: 0.4},
	}
	if got := recognizeShape(rect); len(got) != 5 {
		t.Fatalf("expected snapped 5-point rectangle, got %d points", len(got))
	}

	circle := make([]inkPoint, 24)
	for i := range circle {
		ang := 2 * math.Pi * float64(i) / float64(len(circle)-1)
		circle[i] = inkPoint{
			X:        100 + 40*float32(math.Cos(ang)),
			Y:        100 + 40*float32(math.Sin(ang)),
			Pressure: 0.6,
		}
	}
	if got := recognizeShape(circle); len(got) != 65 {
		t.Fatalf("expected snapped 65-point ellipse, got %d points", len(got))
	}
}

func FuzzRecognizeShape(f *testing.F) {
	encode := func(pts []inkPoint) []byte {
		buf := make([]byte, 0, len(pts)*5)
		for _, p := range pts {
			var rec [5]byte
			binary.LittleEndian.PutUint16(rec[0:2], uint16(int16(clamp(p.X, -8000, 8000))))
			binary.LittleEndian.PutUint16(rec[2:4], uint16(int16(clamp(p.Y, -8000, 8000))))
			rec[4] = uint8(clamp(p.Pressure, 0, 1) * 255)
			buf = append(buf, rec[:]...)
		}
		return buf
	}

	f.Add([]byte{})
	f.Add(encode([]inkPoint{{X: 0, Y: 0, Pressure: 0.5}, {X: 40, Y: 0, Pressure: 0.5}, {X: 80, Y: 0, Pressure: 0.5}, {X: 120, Y: 0, Pressure: 0.5}}))
	f.Add(encode([]inkPoint{{X: 0, Y: 0, Pressure: 0.5}, {X: 100, Y: 0, Pressure: 0.5}, {X: 100, Y: 100, Pressure: 0.5}, {X: 0, Y: 100, Pressure: 0.5}, {X: 0, Y: 0, Pressure: 0.5}}))

	f.Fuzz(func(t *testing.T, data []byte) {
		n := len(data) / 5
		if n > 256 {
			n = 256
		}
		pts := make([]inkPoint, n)
		for i := range n {
			off := i * 5
			x := float32(int16(binary.LittleEndian.Uint16(data[off : off+2])))
			y := float32(int16(binary.LittleEndian.Uint16(data[off+2 : off+4])))
			p := float32(data[off+4]) / 255.0
			pts[i] = inkPoint{X: x, Y: y, Pressure: p}
		}

		snapped := recognizeShape(pts)
		if snapped == nil {
			return
		}
		if len(snapped) < 2 {
			t.Fatalf("recognizeShape returned %d points (< 2)", len(snapped))
		}
		for i, pt := range snapped {
			if math.IsNaN(float64(pt.X)) || math.IsNaN(float64(pt.Y)) || math.IsInf(float64(pt.X), 0) || math.IsInf(float64(pt.Y), 0) {
				t.Fatalf("snapped point %d has non-finite coordinates: %+v", i, pt)
			}
		}
	})
}
