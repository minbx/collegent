package sandboxmod

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/http"

	"github.com/minbx/collegent/internal/module"
	"github.com/minbx/collegent/internal/prompts"
	"github.com/minbx/collegent/internal/provider"
	"github.com/minbx/collegent/internal/sandbox"
	"github.com/minbx/collegent/internal/toolcfg"
	"github.com/minbx/collegent/internal/tools"
)

type viewImageInput struct {
	Path  string `json:"path" jsonschema:"required" jsonschema_description:"A PNG, JPEG, GIF or WebP file, e.g. /nas/shots/start.png or shot.png in /workspace"`
	Frame int    `json:"frame,omitempty" jsonschema_description:"For an animated GIF: which frame to show, from 1 (default 1). The result says how many frames it has."`
}

// maxImageBytes caps one picture shown to a model.
const maxImageBytes = 4 << 20

// Images lets an agent whose model sees pictures look at those on its
// computer or the team NAS: screenshots of the pages it built, charts.
type Images struct{ sv Service }

func NewImages(sv Service) *Images { return &Images{sv: sv} }

func (m *Images) ID() string { return "image" }

func (m *Images) ToolTraits() []module.ToolTrait {
	return []module.ToolTrait{{Name: "view_image", Group: "computer", ReadOnly: true, Catalog: "看电脑或 NAS 上的图片（网页截图、图表），只给能看图的模型。"}}
}

// PromptLine tells agents whose model sees images that they can look at
// screenshots and charts.
func (m *Images) PromptLine(s module.Seat) string {
	if _, ok := accessOf(s.Role); !ok || !s.Run.Sandbox() || !s.Vision {
		return ""
	}
	if s.Role == prompts.Leader {
		return "\n- 你能看图片：view_image 可以看队员放在 /nas 上的截图和图表。验收网页、游戏、图表这类成果时，要求队员把运行截图放到 /nas，自己看过再判断。"
	}
	return "\n- 你能看图片：view_image 可以看电脑上的截图和图表。网页或游戏用 webshot 截图后自己看一遍，确认画面和操作真的对；交给队长或团队看的截图放到 /nas。"
}

func (m *Images) Tools(_ context.Context, s module.Seat) []tools.Tool {
	access, ok := accessOf(s.Role)
	if !ok || !s.Run.Sandbox() || !s.Vision {
		return nil
	}
	who := sandbox.Who{Run: s.Run.ID(), Agent: s.AgentID, Access: access}
	where := "on your computer (/workspace) or the team NAS (/nas)"
	switch access {
	case sandbox.AccessNASRead:
		where = "on the team NAS (/nas), e.g. screenshots your members saved there"
	case sandbox.AccessSolo:
		where = "on your computer (/workspace)"
	}
	return []tools.Tool{tools.NewFunc("view_image",
		"Look at a picture "+where+": a screenshot (see webshot), a chart, a photo. The picture is shown to you with the result.",
		func(ctx context.Context, _ tools.Env, in viewImageInput) (string, error) {
			if settingsOf(s.Run).SandboxMode == toolcfg.SandboxModeNative && access != sandbox.AccessNASRead {
				in.Path = nativeFilePath(in.Path)
			}
			res, err := m.sv.Read(ctx, sandbox.ReadRequest{Who: who, Path: in.Path, MaxBytes: maxImageBytes, Raw: true})
			if err != nil {
				return "", err
			}
			mt := http.DetectContentType(res.Data)
			switch mt {
			case "image/png", "image/jpeg", "image/gif", "image/webp":
			default:
				return "", fmt.Errorf("%s is not a PNG, JPEG, GIF or WebP picture (%s)", res.Path, mt)
			}
			cfg, _, err := image.DecodeConfig(bytes.NewReader(res.Data))
			size := ""
			if err == nil {
				if cfg.Width > 8000 || cfg.Height > 8000 {
					return "", fmt.Errorf("%s is %d×%d; make it smaller than 8000×8000", res.Path, cfg.Width, cfg.Height)
				}
				size = fmt.Sprintf("%d×%d, ", cfg.Width, cfg.Height)
			}
			// Decode the whole picture before the model sees it (Go has no WebP
			// decoder; those go as they are). A damaged one — a CTF picture with
			// a wrong checksum, a cut-off download — makes the model's API refuse
			// the request, and once it is in the conversation every later turn is
			// refused too: run 01a24e50…73b5 died on a PNG with a bad IHDR CRC,
			// and again when it was resumed.
			if mt != "image/webp" {
				if _, _, err := image.Decode(bytes.NewReader(res.Data)); err != nil {
					return "", fmt.Errorf("%s cannot be decoded as a picture (%v), so it is not shown: it may be damaged, perhaps on purpose. Repair or convert it first (pngcheck, Python, ImageMagick), then look at the result", res.Path, err)
				}
			}
			data, note := res.Data, ""
			if mt == "image/gif" {
				still, frames, ok, err := gifFrame(res.Data, in.Frame)
				if err != nil {
					return "", fmt.Errorf("%s: %v", res.Path, err)
				}
				if ok {
					n := max(in.Frame, 1)
					data, mt = still, "image/png"
					note = fmt.Sprintf(" It is an animated GIF of %d frames; this is frame %d as a still picture (frame: n shows another; to compare many, extract them with Python PIL or ImageMagick).", frames, n)
				}
			}
			if !tools.ShowImage(ctx, provider.Image{MediaType: mt, Data: data}) {
				return "", errors.New("pictures cannot be shown here")
			}
			tools.Annotate(ctx, "image", res.Path)
			return fmt.Sprintf("Showing %s (%s%s).%s", res.Path, size, tools.SizeText(res.Size), note), nil
		})}
}
