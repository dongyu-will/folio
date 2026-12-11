package mathfmt

import "encoding/json"

// PathCommand mirrors figra-abi's AbiPathCommand variants.
type PathCommand struct {
	Op  string  `json:"op"`
	X   float64 `json:"x,omitempty"`
	Y   float64 `json:"y,omitempty"`
	CX  float64 `json:"cx,omitempty"`
	CY  float64 `json:"cy,omitempty"`
	C1X float64 `json:"c1x,omitempty"`
	C1Y float64 `json:"c1y,omitempty"`
	C2X float64 `json:"c2x,omitempty"`
	C2Y float64 `json:"c2y,omitempty"`
}

// MathItem represents a single RaTeX drawing instruction relative to (0, baseline).
type MathItem struct {
	Kind      string        `json:"kind"`
	X         float64       `json:"x,omitempty"`
	Y         float64       `json:"y,omitempty"`
	Scale     float64       `json:"scale,omitempty"`
	Font      string        `json:"font,omitempty"`
	CharCode  uint32        `json:"char_code,omitempty"`
	Text      string        `json:"text,omitempty"`
	Color     string        `json:"color,omitempty"`
	Width     float64       `json:"width,omitempty"`
	Height    float64       `json:"height,omitempty"`
	Thickness float64       `json:"thickness,omitempty"`
	Dashed    bool          `json:"dashed,omitempty"`
	Commands  []PathCommand `json:"commands,omitempty"`
	Fill      bool          `json:"fill,omitempty"`
}

// MathLayout is the compiled RaTeX formula layout in DIPs.
type MathLayout struct {
	OK       bool       `json:"ok"`
	Error    string     `json:"error,omitempty"`
	FontSize float64    `json:"font_size"`
	Width    float64    `json:"width"`
	Ascent   float64    `json:"ascent"`
	Descent  float64    `json:"descent"`
	Items    []MathItem `json:"items,omitempty"`
}

// FigraRect matches figra_scene::ScreenRect.
type FigraRect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// FigraDash decodes figra_scene::DashPattern ("solid" | "dashed" | "dotted" | {"custom": [...]})
type FigraDash struct {
	Kind   string
	Custom []float64
}

func (d *FigraDash) UnmarshalJSON(data []byte) error {
	var simple string
	if err := json.Unmarshal(data, &simple); err == nil {
		d.Kind = simple
		d.Custom = nil
		return nil
	}
	var obj struct {
		Custom []float64 `json:"custom"`
	}
	if err := json.Unmarshal(data, &obj); err != nil {
		return err
	}
	d.Kind = "custom"
	d.Custom = obj.Custom
	return nil
}

// FigraPattern decodes figra_scene::FillPattern ("solid" | {"hatch": ...} | {"crosshatch": ...} | {"dots": ...}).
type FigraPattern struct {
	Kind        string
	AngleDeg    float64
	SpacingPx   float64
	StrokeWidth float64
	RadiusPx    float64
}

func (p *FigraPattern) UnmarshalJSON(data []byte) error {
	var simple string
	if err := json.Unmarshal(data, &simple); err == nil {
		p.Kind = simple
		return nil
	}
	var obj map[string]struct {
		AngleDeg    float64 `json:"angle_deg"`
		SpacingPx   float64 `json:"spacing_px"`
		StrokeWidth float64 `json:"stroke_width"`
		RadiusPx    float64 `json:"radius_px"`
	}
	if err := json.Unmarshal(data, &obj); err != nil {
		return err
	}
	for kind, cfg := range obj {
		p.Kind = kind
		p.AngleDeg = cfg.AngleDeg
		p.SpacingPx = cfg.SpacingPx
		p.StrokeWidth = cfg.StrokeWidth
		p.RadiusPx = cfg.RadiusPx
		break
	}
	return nil
}

type FigraStroke struct {
	Color   string    `json:"color"`
	Width   float64   `json:"width"`
	Dash    FigraDash `json:"dash"`
	Opacity float64   `json:"opacity"`
}

type FigraFill struct {
	Color             string       `json:"color"`
	Opacity           float64      `json:"opacity"`
	Pattern           FigraPattern `json:"pattern"`
	BackgroundOpacity float64      `json:"background_opacity"`
}

type FigraItem struct {
	Kind         string        `json:"kind"`
	Commands     []PathCommand `json:"commands,omitempty"`
	Stroke       *FigraStroke  `json:"stroke,omitempty"`
	FillSpec     *FigraFill    `json:"fill,omitempty"`
	Clipped      bool          `json:"clipped,omitempty"`
	X            float64       `json:"x,omitempty"`
	Y            float64       `json:"y,omitempty"`
	RadiusPx     float64       `json:"radius_px,omitempty"`
	Shape        string        `json:"shape,omitempty"`
	FillColor    string        `json:"fill_color,omitempty"`
	Opacity      float64       `json:"opacity,omitempty"`
	TipX         float64       `json:"tip_x,omitempty"`
	TipY         float64       `json:"tip_y,omitempty"`
	Dir          [2]float64    `json:"dir,omitempty"`
	SizePx       float64       `json:"size_px,omitempty"`
	Color        string        `json:"color,omitempty"`
	BoxRect      *FigraRect    `json:"box_rect,omitempty"`
	BaselineY    float64       `json:"baseline_y,omitempty"`
	FontSize     float64       `json:"font_size,omitempty"`
	Latex        string        `json:"latex,omitempty"`
	FallbackText string        `json:"fallback_text,omitempty"`
	Math         *MathLayout   `json:"math,omitempty"`
}

// UnmarshalJSON handles PointMarker where `"fill"` is a hex string while Fill items use `"fill"` as a FigraFill object.
func (it *FigraItem) UnmarshalJSON(data []byte) error {
	type rawItem struct {
		Kind         string          `json:"kind"`
		Commands     []PathCommand   `json:"commands,omitempty"`
		Stroke       *FigraStroke    `json:"stroke,omitempty"`
		FillRaw      json.RawMessage `json:"fill,omitempty"`
		Clipped      bool            `json:"clipped,omitempty"`
		X            float64         `json:"x,omitempty"`
		Y            float64         `json:"y,omitempty"`
		RadiusPx     float64         `json:"radius_px,omitempty"`
		Shape        string          `json:"shape,omitempty"`
		Opacity      float64         `json:"opacity,omitempty"`
		TipX         float64         `json:"tip_x,omitempty"`
		TipY         float64         `json:"tip_y,omitempty"`
		Dir          [2]float64      `json:"dir,omitempty"`
		SizePx       float64         `json:"size_px,omitempty"`
		Color        string          `json:"color,omitempty"`
		BoxRect      *FigraRect      `json:"box_rect,omitempty"`
		BaselineY    float64         `json:"baseline_y,omitempty"`
		FontSize     float64         `json:"font_size,omitempty"`
		Latex        string          `json:"latex,omitempty"`
		FallbackText string          `json:"fallback_text,omitempty"`
		Math         *MathLayout     `json:"math,omitempty"`
	}
	var raw rawItem
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*it = FigraItem{
		Kind:         raw.Kind,
		Commands:     raw.Commands,
		Stroke:       raw.Stroke,
		Clipped:      raw.Clipped,
		X:            raw.X,
		Y:            raw.Y,
		RadiusPx:     raw.RadiusPx,
		Shape:        raw.Shape,
		Opacity:      raw.Opacity,
		TipX:         raw.TipX,
		TipY:         raw.TipY,
		Dir:          raw.Dir,
		SizePx:       raw.SizePx,
		Color:        raw.Color,
		BoxRect:      raw.BoxRect,
		BaselineY:    raw.BaselineY,
		FontSize:     raw.FontSize,
		Latex:        raw.Latex,
		FallbackText: raw.FallbackText,
		Math:         raw.Math,
	}
	if len(raw.FillRaw) > 0 && string(raw.FillRaw) != "null" {
		if raw.Kind == "point_marker" {
			var s string
			if err := json.Unmarshal(raw.FillRaw, &s); err != nil {
				return err
			}
			it.FillColor = s
		} else {
			var f FigraFill
			if err := json.Unmarshal(raw.FillRaw, &f); err != nil {
				return err
			}
			it.FillSpec = &f
		}
	}
	return nil
}

type FigraError struct {
	Line    int    `json:"line"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

type FigraMeta struct {
	Has3D      bool `json:"has_3d"`
	ParamCount int  `json:"param_count"`
	StepCount  int  `json:"step_count"`
}

type FigraRender struct {
	OK           bool         `json:"ok"`
	RuntimeErr   string       `json:"-"`
	Errors       []FigraError `json:"errors,omitempty"`
	Width        float64      `json:"width"`
	Height       float64      `json:"height"`
	Background   string       `json:"background,omitempty"`
	PlotClipRect *FigraRect   `json:"plot_clip_rect,omitempty"`
	Items        []FigraItem  `json:"items,omitempty"`
	Meta         FigraMeta    `json:"meta"`
}

type ParamSpec struct {
	ID    string  `json:"id"`
	Label string  `json:"label"`
	Value float64 `json:"value"`
	Min   float64 `json:"min"`
	Max   float64 `json:"max"`
	Step  float64 `json:"step"`
}

type StepInfo struct {
	Step  uint32 `json:"step"`
	Title string `json:"title,omitempty"`
}

type SessionState struct {
	Has3D                bool        `json:"has_3d"`
	HasInteractivePoints bool        `json:"has_interactive_points"`
	CanReset             bool        `json:"can_reset"`
	ActiveStep           *uint32     `json:"active_step,omitempty"`
	MaxStep              uint32      `json:"max_step"`
	Steps                []StepInfo  `json:"steps,omitempty"`
	Params               []ParamSpec `json:"params,omitempty"`
}

type HitInfo struct {
	NodeID      string `json:"node_id"`
	Kind        string `json:"kind"`
	Interactive bool   `json:"interactive"`
}

type SessionResp struct {
	OK         bool          `json:"ok"`
	RuntimeErr string        `json:"-"`
	Handle     uint32        `json:"handle,omitempty"`
	Errors     []FigraError  `json:"errors,omitempty"`
	Render     *FigraRender  `json:"render,omitempty"`
	State      *SessionState `json:"state,omitempty"`
	Hit        *HitInfo      `json:"hit,omitempty"`
}
