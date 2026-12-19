package bubble

import (
	"bytes"
	"context"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/sixel"
	"golang.org/x/image/draw"

	"github.com/viktordanov/uah/internal/tui/state"
)

// Ask the attached client: TERM inside a pane only describes tmux.
func sixelCell(ctx context.Context) (int, int) {
	pane := os.Getenv("TMUX_PANE")
	if os.Getenv("TMUX") == "" || pane == "" {
		return 0, 0
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "tmux", "display-message", "-p", "-t", pane, "#{sixel_support} #{client_cell_width} #{client_cell_height} #{client_termfeatures}").Output()
	fields := strings.Fields(string(out))
	if err != nil || len(fields) != 4 || fields[0] != "1" || !strings.Contains(","+fields[3]+",", ",sixel,") {
		return 0, 0
	}
	w, _ := strconv.Atoi(fields[1])
	h, _ := strconv.Atoi(fields[2])
	if w < 4 || h < 6 || w > 256 || h > 256 {
		return 0, 0
	}

	return w, h
}

func readScreenshot(ctx context.Context, l state.FileLink, w, h int) state.PeekLoaded {
	out := state.PeekLoaded{Link: l, Note: "image preview unavailable · o open"}

	cw, ch := sixelCell(ctx)
	if cw == 0 || w < 3 || h < 3 {
		return out
	}
	data, cut, err := readHead(l.Path, 16<<20)
	if err != nil {
		out.Note = err.Error()
		return out
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if cut || err != nil || (format != "png" && format != "jpeg") || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 24000000/cfg.Height {
		return out
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil || ctx.Err() != nil {
		return out
	}
	// Leave room for the last six-pixel band, and stay below tmux's DCS limit.
	scale := min(1.0, float64(min(1200, (w-2)*cw))/float64(cfg.Width), float64(min(1200, (h-2)*ch/6*6))/float64(cfg.Height))
	for range 4 {
		pw, ph := max(1, int(scale*float64(cfg.Width))), max(1, int(scale*float64(cfg.Height)))
		canvas := image.NewRGBA(image.Rect(0, 0, pw, ph))
		draw.Draw(canvas, canvas.Bounds(), image.White, image.Point{}, draw.Src)
		draw.ApproxBiLinear.Scale(canvas, canvas.Bounds(), src, src.Bounds(), draw.Over, nil)
		var b bytes.Buffer
		if err := new(sixel.Encoder).Encode(&b, canvas); err != nil || ctx.Err() != nil {
			return out
		}
		if b.Len() < 950000 {
			out.Picture = &state.PeekImage{Cols: (pw + cw - 1) / cw, Rows: ((ph+5)/6*6 + ch - 1) / ch, Seq: ansi.SixelGraphics(0, 1, 0, b.Bytes())}
			out.Note = ""
			return out
		}
		scale *= 0.65
	}

	return out
}
