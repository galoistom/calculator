//go:build gui && (!js || !wasm)

package gui

import (
	"math"
	"time"
)

// CursorRect holds a pixel-space cursor rectangle.
type CursorRect struct {
	X, Y, W, H int
}

// TrailPoint is a floating-point 2D corner coordinate for the cursor trail quad.
type TrailPoint struct {
	X, Y float32
}

// TrailQuad stores the four corners of the exponential-decay cursor trail (TL, TR, BR, BL).
type TrailQuad [4]TrailPoint

// CursorTrail tracks a Kitty/my-qemacs-style 4-corner exponential-decay quad trailing behind the cursor.
// The real caret always snaps immediately to Target; only the presentation-layer trail interpolates.
type CursorTrail struct {
	target     CursorRect
	haveTarget bool
	active     bool
	cornerX    [4]float32
	cornerY    [4]float32
	lastTime   time.Time
	haveTime   bool
}

const (
	decayFastRatio  float32 = 0.22
	convergeEpsilon float32 = 0.5
	maxStepDt               = 0.05
	ln1024          float32 = 6.9314718 // 10 * ln(2), matching exp2(-10 * dt / decay)
)

var (
	cornerDirX = [4]float32{-1, 1, 1, -1}
	cornerDirY = [4]float32{-1, -1, 1, 1}
)

func targetCorner(r CursorRect, i int) (float32, float32) {
	switch i {
	case 0:
		return float32(r.X), float32(r.Y)
	case 1:
		return float32(r.X + r.W), float32(r.Y)
	case 2:
		return float32(r.X + r.W), float32(r.Y + r.H)
	default:
		return float32(r.X), float32(r.Y + r.H)
	}
}

func (t *CursorTrail) snapCorners() {
	for i := 0; i < 4; i++ {
		cx, cy := targetCorner(t.target, i)
		t.cornerX[i] = cx
		t.cornerY[i] = cy
	}
	t.active = false
}

// Active reports whether the trail is currently animating.
func (t *CursorTrail) Active() bool { return t.active }

// Cancel forgets the previous cursor target (e.g. on resize, zoom, or hidden cursor).
func (t *CursorTrail) Cancel() {
	t.haveTarget = false
	t.active = false
	t.haveTime = false
}

// Snap immediately collapses the trail onto the current target.
func (t *CursorTrail) Snap() {
	if t.haveTarget {
		t.snapCorners()
	} else {
		t.active = false
	}
}

// Track registers the latest cursor rectangle and activates the trail when movement meets threshold.
func (t *CursorTrail) Track(target CursorRect, durationMs, threshold int) {
	prev := t.target
	if !t.haveTarget || durationMs <= 0 {
		t.target = target
		t.haveTarget = true
		t.snapCorners()
		return
	}
	if target == prev {
		return
	}

	dx := target.X - prev.X
	if dx < 0 {
		dx = -dx
	}
	dy := target.Y - prev.Y
	if dy < 0 {
		dy = -dy
	}
	// Use min cell size so stepping between ASCII and wide CJK glyphs still counts as 1 cell.
	cellW := target.W
	if prev.W > 0 && prev.W < cellW {
		cellW = prev.W
	}
	if cellW < 1 {
		cellW = 1
	}
	cellH := target.H
	if prev.H > 0 && prev.H < cellH {
		cellH = prev.H
	}
	if cellH < 1 {
		cellH = 1
	}
	cellsMoved := (dx+cellW/2)/cellW + (dy+cellH/2)/cellH

	t.target = target
	if threshold <= 0 || t.active || cellsMoved >= threshold {
		t.active = true
	} else {
		t.snapCorners()
	}
}

// Advance steps the four corners toward the target using direction-weighted exponential decay.
// Returns true while the trail is still animating.
func (t *CursorTrail) Advance(now time.Time, durationMs int) bool {
	var dt float64
	if !t.haveTime {
		t.lastTime = now
		t.haveTime = true
		dt = 1.0 / 60.0
	} else {
		dt = now.Sub(t.lastTime).Seconds()
		if dt < 0 {
			dt = 0
		} else if dt > maxStepDt {
			dt = maxStepDt
		}
		t.lastTime = now
	}

	if durationMs <= 0 {
		if t.haveTarget {
			t.snapCorners()
		}
		return false
	}
	if !t.active || !t.haveTarget {
		return false
	}
	if dt <= 0 {
		return true
	}

	decaySlow := float32(durationMs) / 1000.0
	if decaySlow < 0.01 {
		decaySlow = 0.01
	}
	decayFast := decaySlow * decayFastRatio
	if decayFast < 0.005 {
		decayFast = 0.005
	}

	var dx, dy, dot [4]float32
	var moving [4]bool
	minDot := float32(math.MaxFloat32)
	maxDot := float32(-math.MaxFloat32)

	for i := 0; i < 4; i++ {
		tx, ty := targetCorner(t.target, i)
		dx[i] = tx - t.cornerX[i]
		dy[i] = ty - t.cornerY[i]
		dist := float32(math.Hypot(float64(dx[i]), float64(dy[i])))
		if dist >= 1e-6 {
			moving[i] = true
			dot[i] = (dx[i]*cornerDirX[i] + dy[i]*cornerDirY[i]) / dist
			if dot[i] < minDot {
				minDot = dot[i]
			}
			if dot[i] > maxDot {
				maxDot = dot[i]
			}
		}
	}

	anyRemaining := false
	dotSpan := maxDot - minDot
	for i := 0; i < 4; i++ {
		tx, ty := targetCorner(t.target, i)
		if moving[i] {
			decay := decaySlow
			if dotSpan >= 1e-5 {
				decay = decaySlow + (decayFast-decaySlow)*((dot[i]-minDot)/dotSpan)
			}
			step := float32(1.0 - math.Exp(float64(-ln1024*float32(dt)/decay)))
			t.cornerX[i] += dx[i] * step
			t.cornerY[i] += dy[i] * step
		}
		if float32(math.Abs(float64(tx-t.cornerX[i]))) > convergeEpsilon ||
			float32(math.Abs(float64(ty-t.cornerY[i]))) > convergeEpsilon {
			anyRemaining = true
		}
	}

	if !anyRemaining {
		t.snapCorners()
		return false
	}
	return true
}

// Quad returns the current 4 interpolated corner coordinates.
func (t *CursorTrail) Quad() TrailQuad {
	var q TrailQuad
	for i := 0; i < 4; i++ {
		q[i] = TrailPoint{X: t.cornerX[i], Y: t.cornerY[i]}
	}
	return q
}

func cross2d(a, b, c TrailPoint) float32 {
	return (b.X-a.X)*(c.Y-a.Y) - (b.Y-a.Y)*(c.X-a.X)
}

// Triangulate splits the trail quad into two triangles (6 vertices), choosing the diagonal
// that handles both convex and concave/bow-tie quads cleanly.
func (t *CursorTrail) Triangulate() [6]TrailPoint {
	p := t.Quad()
	s0 := cross2d(p[0], p[1], p[2])
	s2 := cross2d(p[2], p[3], p[0])
	if (s0 >= 0 && s2 >= 0) || (s0 <= 0 && s2 <= 0) {
		return [6]TrailPoint{p[0], p[1], p[2], p[0], p[2], p[3]}
	}
	return [6]TrailPoint{p[1], p[2], p[3], p[1], p[3], p[0]}
}
