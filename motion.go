package main

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Unified Apple-inspired motion language for Folio.
var (
	animMicro             = ui.Animation{Duration: 110 * time.Millisecond, Ease: ui.EaseOut, Oklab: true}
	animPress             = ui.Animation{Spring: ui.SpringOptions{Duration: 180 * time.Millisecond, Bounce: 0}}
	animControl           = ui.Animation{Spring: ui.SpringOptions{Duration: 240 * time.Millisecond, Bounce: 0.08}}
	animSurface           = ui.Animation{Spring: ui.SpringOptions{Duration: 280 * time.Millisecond, Bounce: 0.05}}
	animLayout            = ui.Animation{Spring: ui.SpringOptions{Duration: 300 * time.Millisecond, Bounce: 0}}
	animCamera            = ui.Animation{Spring: ui.SpringOptions{Duration: 340 * time.Millisecond, Bounce: 0}}
	animContent           = ui.Animation{Spring: ui.SpringOptions{Duration: 240 * time.Millisecond, Bounce: 0}}
	animFade              = ui.Animation{Duration: 180 * time.Millisecond, Ease: ui.EaseOut, NonMotion: true}
	shapeSnapDur          = 240 * time.Millisecond
	splitSaveDebounce     = 220 * time.Millisecond
	cardDoubleClickWindow = 350 * time.Millisecond
)

var (
	trColorMicro = ui.Animate(&ui.Transition{
		Colors:    true,
		Shadow:    true,
		Animation: animMicro,
	})
	trCardFilter = ui.Animate(&ui.Transition{
		Colors:    true,
		Shadow:    true,
		Opacity:   true,
		Animation: animMicro,
	})
	trScrim = s.Of(
		s.Enter(s.Opacity(0)),
		s.Exit(s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Opacity:      true,
			Animation:    animFade,
			ExitDuration: 140 * time.Millisecond,
			ExitEase:     ui.EaseIn,
		}),
	)
	trModalCard = s.Of(
		s.Enter(s.Y(14), s.Scale(0.96), s.Opacity(0)),
		s.Exit(s.Y(8), s.Scale(0.97), s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Pose:         true,
			Opacity:      true,
			Animation:    animSurface,
			ExitDuration: 150 * time.Millisecond,
			ExitEase:     ui.EaseIn,
		}),
	)
	trPopover = s.Of(
		s.Enter(s.Y(-6), s.Scale(0.96), s.Opacity(0)),
		s.Exit(s.Y(-4), s.Scale(0.97), s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Pose:         true,
			Opacity:      true,
			Flip:         true,
			Animation:    animSurface,
			ExitDuration: 120 * time.Millisecond,
			ExitEase:     ui.EaseIn,
		}),
	)
	trToast = s.Of(
		s.Enter(s.Y(-12), s.Scale(0.96), s.Opacity(0)),
		s.Exit(s.Y(-10), s.Scale(0.96), s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Pose:         true,
			Opacity:      true,
			Animation:    animSurface,
			ExitDuration: 150 * time.Millisecond,
			ExitEase:     ui.EaseIn,
		}),
	)
	trFloatingBar = s.Of(
		s.Enter(s.Y(6), s.Scale(0.96), s.Opacity(0)),
		s.Exit(s.Y(4), s.Scale(0.97), s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation:    animControl,
			Position:     true,
			Colors:       true,
			Shadow:       true,
			Pose:         true,
			Opacity:      true,
			ExitDuration: 120 * time.Millisecond,
			ExitEase:     ui.EaseIn,
		}),
	)
	trFloatingBarStatic = s.Of(
		s.Enter(s.Y(6), s.Scale(0.96), s.Opacity(0)),
		s.Exit(s.Y(4), s.Scale(0.97), s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation:    animControl,
			Colors:       true,
			Shadow:       true,
			Pose:         true,
			Opacity:      true,
			ExitDuration: 120 * time.Millisecond,
			ExitEase:     ui.EaseIn,
		}),
	)
	trFloatingPillPress = s.Of(
		s.Pressed(s.Scale(0.97)),
		s.Enter(s.Y(6), s.Scale(0.96), s.Opacity(0)),
		s.Exit(s.Y(4), s.Scale(0.97), s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation:    animControl,
			Colors:       true,
			Shadow:       true,
			Pose:         true,
			Opacity:      true,
			ExitDuration: 120 * time.Millisecond,
			ExitEase:     ui.EaseIn,
		}),
	)
	// Non-collapsing panel transitions keep full layout bounds at t=0 so
	// newly opened panels can receive clicks immediately while still collapsing on Exit.
	trPanelSlideV = s.Of(
		s.Enter(s.Y(-6), s.Opacity(0)),
		s.Exit(s.Collapse(true), s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation:    animLayout,
			Height:       true,
			Pose:         true,
			Opacity:      true,
			ExitDuration: 160 * time.Millisecond,
			ExitEase:     ui.EaseIn,
		}),
	)
	trPanelSlideH = s.Of(
		s.Enter(s.X(-12), s.Opacity(0)),
		s.Exit(s.Collapse(true), s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation:    animLayout,
			Width:        true,
			Pose:         true,
			Opacity:      true,
			ExitDuration: 180 * time.Millisecond,
			ExitEase:     ui.EaseIn,
		}),
	)
	trCrossfade = s.Of(
		s.Enter(s.Opacity(0)),
		s.Exit(s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation:    animFade,
			Opacity:      true,
			ExitDuration: 130 * time.Millisecond,
			ExitEase:     ui.EaseIn,
		}),
	)
	trCrossfadePress = s.Of(
		s.Pressed(s.Scale(0.97)),
		s.Enter(s.Opacity(0)),
		s.Exit(s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation:    animFade,
			Pose:         true,
			Opacity:      true,
			ExitDuration: 130 * time.Millisecond,
			ExitEase:     ui.EaseIn,
		}),
	)
)

func trPageSlide(dir float32) s.Attr {
	return s.Of(
		s.Enter(s.X(20*dir), s.Opacity(0)),
		s.Exit(s.X(-14*dir), s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation:    animSurface,
			Pose:         true,
			Opacity:      true,
			ExitDuration: 160 * time.Millisecond,
			ExitEase:     ui.EaseIn,
		}),
	)
}

func childExitSlide(dir float32) []s.Attr {
	return []s.Attr{s.X(-14 * dir), s.Opacity(0)}
}

var (
	ctNumeric = ui.ContentTransition{Numeric: true, Animation: animContent}
	ctIcon    = ui.ContentTransition{Animation: animContent}
	ctText    = ui.ContentTransition{Animation: animContent}
)

// pressPoseAttr applies tactile press scale alongside color/shadow transitions.
func pressPoseAttr(disabled bool) s.Attr {
	if disabled {
		return trColorMicro
	}
	return s.Of(
		s.Pressed(s.Scale(0.97)),
		ui.Animate(&ui.Transition{
			Colors:    true,
			Shadow:    true,
			Pose:      true,
			Animation: animPress,
		}),
	)
}

// chevronPoseAttr rotates a disclosure chevron smoothly between collapsed (0) and expanded (90).
func chevronPoseAttr(expanded func() bool) s.Attr {
	return s.Of(
		s.Rotate(func() float32 {
			if expanded() {
				return 90
			}
			return 0
		}),
		ui.Animate(&ui.Transition{
			Pose:      true,
			Animation: animControl,
		}),
	)
}

// selectScalePoseAttr gives swatches subtle selection pop and press depression.
func selectScalePoseAttr(selected func() bool) s.Attr {
	return s.Of(
		s.Scale(func() float32 {
			if selected() {
				return 1.12
			}
			return 1
		}),
		s.Pressed(s.Scale(0.94)),
		ui.Animate(&ui.Transition{
			Colors:    true,
			Shadow:    true,
			Pose:      true,
			Animation: animControl,
		}),
	)
}

var errorShakeFrames = []ui.Keyframe{
	{At: 0, Value: 0},
	{At: 50 * time.Millisecond, Value: -4.5, Ease: ui.EaseOut},
	{At: 105 * time.Millisecond, Value: 4.5, Ease: ui.EaseInOut},
	{At: 160 * time.Millisecond, Value: -2.5, Ease: ui.EaseInOut},
	{At: 210 * time.Millisecond, Value: 1.5, Ease: ui.EaseInOut},
	{At: 260 * time.Millisecond, Value: 0, Ease: ui.EaseOut},
}

// errorShakeAttr plays a damped horizontal shake when run > 0 changes.
// When run == 0 it stays idle so initial frames never allocate keyframe motion.
func errorShakeAttr(run func() uint64) s.Attr {
	kf := ui.NewAnimated(0, ui.Animation{})
	ui.Watch(run, func(n, _ uint64) {
		if n > 0 {
			kf.Play(errorShakeFrames)
		}
	})
	return ui.LivePose(ui.AnimatedPose{X: kf})
}

type segmentMatchKey struct{ group string }

func trSegmentPill(group string) s.Attr {
	return ui.Animate(&ui.Transition{
		Match:     segmentMatchKey{group: group},
		Animation: animControl,
		Position:  true,
		Size:      true,
	})
}

const (
	cameraScaleEps = 0.0005
	cameraPanEps   = 0.05
)

var cameraSpringOmega = 2 * math.Pi / animCamera.Spring.Duration.Seconds()

type spring1D struct {
	pos    float64
	vel    float64
	target float64
}

func (sp *spring1D) advance(dt, omega float64) {
	if dt <= 0 {
		return
	}
	// Critically damped spring: y(t) = (c1 + c2*t) * exp(-omega*t).
	c1 := sp.pos - sp.target
	c2 := sp.vel + omega*c1
	exp := math.Exp(-omega * dt)
	y := c1 + c2*dt
	sp.pos = sp.target + y*exp
	sp.vel = (c2 - omega*y) * exp
}

func (sp *spring1D) settled(eps, omega float64) bool {
	return math.Abs(sp.pos-sp.target) <= eps && math.Abs(sp.vel) <= eps*omega
}

func (sp *spring1D) snap() {
	sp.pos = sp.target
	sp.vel = 0
}

// cameraSpring drives smooth, interruptible critically damped mindmap camera transitions.
type cameraSpring struct {
	active bool
	at     time.Time
	s      spring1D
	x      spring1D
	y      spring1D
}

func (cs *cameraSpring) start(fromS, fromX, fromY, toS, toX, toY float32, now time.Time) {
	if now.IsZero() {
		now = time.Now()
	}
	if cs.active {
		if dt := now.Sub(cs.at).Seconds(); dt > 0 {
			cs.s.advance(dt, cameraSpringOmega)
			cs.x.advance(dt, cameraSpringOmega)
			cs.y.advance(dt, cameraSpringOmega)
		}
		cs.s.target = float64(toS)
		cs.x.target = float64(toX)
		cs.y.target = float64(toY)
		cs.at = now
		return
	}
	cs.s = spring1D{pos: float64(fromS), target: float64(toS)}
	cs.x = spring1D{pos: float64(fromX), target: float64(toX)}
	cs.y = spring1D{pos: float64(fromY), target: float64(toY)}
	cs.at = now
	cs.active = true
}

func (cs *cameraSpring) cancel() {
	cs.active = false
	cs.s.vel = 0
	cs.x.vel = 0
	cs.y.vel = 0
}

func (cs *cameraSpring) step(now time.Time, reduceMotion bool) (s, x, y float32, moving bool) {
	if !cs.active {
		return float32(cs.s.pos), float32(cs.x.pos), float32(cs.y.pos), false
	}
	if reduceMotion {
		cs.s.snap()
		cs.x.snap()
		cs.y.snap()
		cs.active = false
		return float32(cs.s.pos), float32(cs.x.pos), float32(cs.y.pos), false
	}
	if now.IsZero() {
		now = time.Now()
	}
	if dt := now.Sub(cs.at).Seconds(); dt > 0 {
		cs.s.advance(dt, cameraSpringOmega)
		cs.x.advance(dt, cameraSpringOmega)
		cs.y.advance(dt, cameraSpringOmega)
	}
	cs.at = now
	if cs.s.settled(cameraScaleEps, cameraSpringOmega) &&
		cs.x.settled(cameraPanEps, cameraSpringOmega) &&
		cs.y.settled(cameraPanEps, cameraSpringOmega) {
		cs.s.snap()
		cs.x.snap()
		cs.y.snap()
		cs.active = false
		return float32(cs.s.pos), float32(cs.x.pos), float32(cs.y.pos), false
	}
	return float32(cs.s.pos), float32(cs.x.pos), float32(cs.y.pos), true
}

// fadeTracker tracks paint-only opacity fades by key and auto-prunes elapsed entries.
type fadeTracker struct {
	starts map[string]time.Time
}

func (f *fadeTracker) start(key string, now time.Time) {
	if f.starts == nil {
		f.starts = make(map[string]time.Time)
	}
	f.starts[key] = now
}

func (f *fadeTracker) progress(key string, now time.Time, dur time.Duration, reduceMotion bool) (float32, bool) {
	if len(f.starts) == 0 {
		return 1, false
	}
	st, ok := f.starts[key]
	if !ok {
		return 1, false
	}
	if reduceMotion || dur <= 0 {
		delete(f.starts, key)
		return 1, false
	}
	elapsed := now.Sub(st)
	if elapsed < 0 {
		return 0, true
	}
	if elapsed >= dur {
		delete(f.starts, key)
		f.prune(now, dur)
		return 1, false
	}
	if len(f.starts) > 8 {
		f.prune(now, dur)
	}
	t := float32(elapsed) / float32(dur)
	return ui.EaseOut(t), true
}

func (f *fadeTracker) prune(now time.Time, dur time.Duration) {
	if len(f.starts) == 0 {
		return
	}
	for k, st := range f.starts {
		if dur <= 0 || now.Sub(st) >= dur {
			delete(f.starts, k)
		}
	}
}

func (f *fadeTracker) clear() {
	clear(f.starts)
}
