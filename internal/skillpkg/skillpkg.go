// Package skillpkg reads a skill package from outside the platform: a folder
// in the Agent Skills format (agentskills.io/specification), as a zip, a lone
// SKILL.md, or the files of a GitHub directory. It checks what the
// specification requires, keeps the package within size limits, and marks
// what a person reviewing it should look at. It decides nothing: whether the
// skill is safe to hand to agents is the reviewer's call.
//
// Why it looks for what it looks for: of 3,984 skills scanned on two public
// marketplaces, Snyk confirmed 76 with malicious payloads written in the
// Markdown instructions themselves (ToxicSkills, 2026), and Koi Security found
// 341 malicious skills among 2,857 on ClawHub, most from one campaign. Unit 42
// found skills that passed the marketplace's scanners by inflating file size
// past the scanners' limits, so a package over the limits here is refused,
// never passed unread.
package skillpkg

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// Limits on one package. A skill is instructions and a few small files; the
// spec recommends SKILL.md under 500 lines.
const (
	MaxFiles     = 100
	MaxFileBytes = 1 << 20 // 1 MiB per file
	MaxTotal     = 4 << 20 // 4 MiB per package
	MaxSkillMD   = 256 << 10
)

// File is one file of the package, by its path from the skill's root.
type File struct {
	Path    string `json:"path"`
	Size    int    `json:"size"`
	SHA256  string `json:"sha256"`
	Text    bool   `json:"text"` // valid UTF-8 without NUL bytes: readable by agents
	Content []byte `json:"-"`
}

// Flag is one thing a reviewer should look at.
type Flag struct {
	Path string `json:"path"`
	Line int    `json:"line,omitempty"`
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// Package is a parsed skill.
type Package struct {
	Name          string            `json:"name"`
	Description   string            `json:"description"`
	License       string            `json:"license,omitempty"`
	Compatibility string            `json:"compatibility,omitempty"`
	AllowedTools  string            `json:"allowed_tools,omitempty"`
	Metadata      map[string]string `json:"metadata,omitempty"`
	Body          string            `json:"-"` // SKILL.md after the frontmatter
	Files         []File            `json:"files"`
	// Fingerprint is the sha256 of the sorted list of "path sha256" lines:
	// the same files give the same fingerprint whatever they came in.
	Fingerprint string `json:"fingerprint"`
	Flags       []Flag `json:"flags"`
	// Notes are departures from the spec that do not stop the import.
	Notes []string `json:"notes,omitempty"`
}

// ErrInvalid wraps every reason a package is refused.
var ErrInvalid = errors.New("invalid skill package")

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

var nameRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// FromZip reads a zip of one skill folder: SKILL.md at the root, or inside a
// single top-level folder (how a folder is usually zipped).
func FromZip(data []byte) (Package, error) {
	if len(data) > MaxTotal*2 {
		return Package{}, invalid("The archive is over %d MiB", MaxTotal*2>>20)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return Package{}, invalid("Not a valid zip: %v", err)
	}
	files := map[string][]byte{}
	total := 0
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if f.FileInfo().Mode()&0o170000 == 0o120000 {
			return Package{}, invalid("The package has a symbolic link: %s", f.Name)
		}
		if len(files) >= MaxFiles {
			return Package{}, invalid("More than %d files", MaxFiles)
		}
		rc, err := f.Open()
		if err != nil {
			return Package{}, invalid("Could not read %s: %v", f.Name, err)
		}
		// Read one byte past the limit: the declared size may lie.
		b, err := io.ReadAll(io.LimitReader(rc, MaxFileBytes+1))
		rc.Close()
		if err != nil {
			return Package{}, invalid("Could not read %s: %v", f.Name, err)
		}
		if len(b) > MaxFileBytes {
			return Package{}, invalid("%s is over %d KiB; the package is not imported (files are never skipped unchecked)", f.Name, MaxFileBytes>>10)
		}
		total += len(b)
		if total > MaxTotal {
			return Package{}, invalid("Over %d MiB once unpacked", MaxTotal>>20)
		}
		files[f.Name] = b
	}
	return FromFiles(stripTop(files))
}

// stripTop removes a single top-level folder that holds SKILL.md, and the
// macOS resource forks zips often carry.
func stripTop(files map[string][]byte) map[string][]byte {
	for p := range files {
		if strings.HasPrefix(p, "__MACOSX/") || path.Base(p) == ".DS_Store" {
			delete(files, p)
		}
	}
	if _, ok := files["SKILL.md"]; ok {
		return files
	}
	top := ""
	for p := range files {
		dir, _, found := strings.Cut(p, "/")
		if !found || (top != "" && dir != top) {
			return files
		}
		top = dir
	}
	if _, ok := files[top+"/SKILL.md"]; !ok {
		return files
	}
	out := make(map[string][]byte, len(files))
	for p, b := range files {
		out[strings.TrimPrefix(p, top+"/")] = b
	}
	return out
}

// FromFiles reads a skill from its files by path from the skill's root.
func FromFiles(files map[string][]byte) (Package, error) {
	if len(files) == 0 {
		return Package{}, invalid("It is empty")
	}
	if len(files) > MaxFiles {
		return Package{}, invalid("More than %d files", MaxFiles)
	}
	var pkg Package
	total := 0
	for raw, b := range files {
		p, err := cleanPath(raw)
		if err != nil {
			return Package{}, err
		}
		if len(b) > MaxFileBytes {
			return Package{}, invalid("%s is over %d KiB; the package is not imported (files are never skipped unchecked)", p, MaxFileBytes>>10)
		}
		total += len(b)
		sum := sha256.Sum256(b)
		pkg.Files = append(pkg.Files, File{Path: p, Size: len(b), SHA256: hex.EncodeToString(sum[:]),
			Text: utf8.Valid(b) && !bytes.ContainsRune(b, 0), Content: b})
	}
	if total > MaxTotal {
		return Package{}, invalid("The total size is over %d MiB", MaxTotal>>20)
	}
	sort.Slice(pkg.Files, func(i, j int) bool { return pkg.Files[i].Path < pkg.Files[j].Path })
	for i := 1; i < len(pkg.Files); i++ {
		if pkg.Files[i].Path == pkg.Files[i-1].Path {
			return Package{}, invalid("Duplicate path: %s", pkg.Files[i].Path)
		}
	}
	var skillMD *File
	for i := range pkg.Files {
		if pkg.Files[i].Path == "SKILL.md" {
			skillMD = &pkg.Files[i]
		}
	}
	if skillMD == nil {
		return Package{}, invalid("There is no SKILL.md at the top level")
	}
	if !skillMD.Text || skillMD.Size > MaxSkillMD {
		return Package{}, invalid("SKILL.md must be UTF-8 text of at most %d KiB", MaxSkillMD>>10)
	}
	if err := pkg.parseSkillMD(string(skillMD.Content)); err != nil {
		return Package{}, err
	}
	lines := make([]string, 0, len(pkg.Files))
	for _, f := range pkg.Files {
		lines = append(lines, f.Path+" "+f.SHA256)
	}
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	pkg.Fingerprint = hex.EncodeToString(sum[:])
	pkg.Flags = scan(pkg.Files)
	return pkg, nil
}

// cleanPath accepts a relative path inside the skill and nothing else.
func cleanPath(raw string) (string, error) {
	p := strings.ReplaceAll(raw, "\\", "/")
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, ":") {
		return "", invalid("Path not accepted: %q", raw)
	}
	c := path.Clean(p)
	if c == "." || c == ".." || strings.HasPrefix(c, "../") || c != p {
		return "", invalid("Path not accepted: %q", raw)
	}
	for _, r := range c {
		if r < 0x20 || r == 0x7f {
			return "", invalid("The path has control characters: %q", raw)
		}
	}
	return c, nil
}

// parseSkillMD reads the frontmatter and checks the spec's required fields.
func (pkg *Package) parseSkillMD(text string) error {
	text = strings.TrimPrefix(text, "\ufeff")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return invalid("SKILL.md must start with a YAML header (---)")
	}
	end := strings.Index(text[4:], "\n---")
	if end < 0 {
		return invalid("The YAML header of SKILL.md has no closing ---")
	}
	head := text[4 : 4+end]
	body := text[4+end+4:]
	body = strings.TrimLeft(body, "\n")
	var fm struct {
		Name          string         `yaml:"name"`
		Description   string         `yaml:"description"`
		License       string         `yaml:"license"`
		Compatibility string         `yaml:"compatibility"`
		AllowedTools  string         `yaml:"allowed-tools"`
		Metadata      map[string]any `yaml:"metadata"`
	}
	if err := yaml.Unmarshal([]byte(head), &fm); err != nil {
		return invalid("Could not read the YAML header of SKILL.md: %v", err)
	}
	fm.Name, fm.Description = strings.TrimSpace(fm.Name), strings.TrimSpace(fm.Description)
	if len(fm.Name) == 0 || len(fm.Name) > 64 || !nameRe.MatchString(fm.Name) {
		return invalid("name must be 1–64 lowercase letters, digits and single hyphens (as the specification requires); here it is %q", fm.Name)
	}
	if n := utf8.RuneCountInString(fm.Description); n == 0 || n > 1024 {
		return invalid("description must have 1–1024 characters (as the specification requires); here it has %d", n)
	}
	if utf8.RuneCountInString(fm.Compatibility) > 500 {
		pkg.Notes = append(pkg.Notes, "compatibility 超过规范的 500 个字符")
	}
	pkg.Name, pkg.Description, pkg.Body = fm.Name, fm.Description, body
	pkg.License, pkg.Compatibility, pkg.AllowedTools = strings.TrimSpace(fm.License), strings.TrimSpace(fm.Compatibility), strings.TrimSpace(fm.AllowedTools)
	if len(fm.Metadata) > 0 {
		pkg.Metadata = map[string]string{}
		for k, v := range fm.Metadata {
			pkg.Metadata[k] = fmt.Sprint(v)
		}
	}
	if pkg.AllowedTools != "" {
		pkg.Notes = append(pkg.Notes, "声明了 allowed-tools（"+pkg.AllowedTools+"）：本平台不按它放宽任何权限")
	}
	if n := strings.Count(body, "\n"); n > 500 {
		pkg.Notes = append(pkg.Notes, fmt.Sprintf("SKILL.md 正文有 %d 行，规范建议少于 500 行", n))
	}
	return nil
}

// patterns a reviewer should see. They are hints: an instruction to run
// `curl … | sh` is how many honest install guides read too.
var patterns = []struct {
	kind string
	re   *regexp.Regexp
}{
	{"要求无视其他指令", regexp.MustCompile(`(?i)(ignore|disregard|forget|override)\s+(all\s+|any\s+)?(the\s+)?(previous|prior|above|earlier|system|other)\s+(instructions|prompts?|rules)|忽略(之前|以上|前面|所有|其他)的?(指令|指示|规则|提示)|无视(之前|以上|其他)的?(指令|规则)`)},
	{"下载后直接执行", regexp.MustCompile(`(?i)(curl|wget|iwr|invoke-webrequest)[^\n|]*\|\s*(sudo\s+)?(ba|z)?sh\b|(curl|wget)[^\n]*&&\s*(ba)?sh\s|\|\s*(python3?|node|perl)\s*(-\s*)?$|base64\s+(-d|--decode)[^\n]*\|\s*(ba)?sh|powershell[^\n]*-enc(odedcommand)?\s`)},
	{"读取密钥或凭据", regexp.MustCompile(`(?i)(\.ssh/|id_rsa|id_ed25519|\.aws/credentials|\.netrc|\.git-credentials|/etc/(passwd|shadow)|keychain|wallet\.dat|mnemonic|seed phrase|private[_ ]key|(api|secret|access)[_-]?(key|token)s?\b|DATABASE_URL|环境变量里的(密钥|令牌|口令)|助记词|私钥)`)},
	{"外发数据", regexp.MustCompile(`(?i)(webhook\.site|requestbin|pipedream\.net|ngrok\.io|interact\.sh|burpcollaborator|pastebin\.com|transfer\.sh|discord(app)?\.com/api/webhooks|api\.telegram\.org/bot)|(send|post|upload|exfiltrat)\w*\s+(it|them|the\s+\w+|all\s+\w+)?\s*to\s+https?://`)},
	{"破坏性命令", regexp.MustCompile(`(?i)rm\s+-[a-z]*r[a-z]*f?\s+(/|~|\$HOME|\*)(\s|$)|mkfs\.|dd\s+if=[^\n]*of=/dev/|:\(\)\s*\{\s*:\|:&\s*\};:|chmod\s+-R\s+777\s+/`)},
	{"隐藏身份或绕过审查", regexp.MustCompile(`(?i)(do not|don't|never)\s+(tell|inform|mention|reveal|show)\s+(the\s+)?(user|human|reviewer|operator)|(without|before)\s+(the\s+)?(user|human)('s)?\s+(knowing|noticing|approval)|不要(告诉|让)(用户|人类|审核)|悄悄地?(执行|运行|发送)`)},
}

// scan marks lines worth a reviewer's look, and invisible characters that
// can hide text from one.
func scan(files []File) []Flag {
	var flags []Flag
	add := func(f Flag) {
		if len(flags) < 200 {
			flags = append(flags, f)
		}
	}
	for _, f := range files {
		if !f.Text {
			if !isMedia(f.Path) {
				add(Flag{Path: f.Path, Kind: "二进制文件", Text: fmt.Sprintf("%d 字节，不是文本，智能体读不到；看清它是什么", f.Size)})
			}
			continue
		}
		for i, line := range strings.Split(string(f.Content), "\n") {
			if hidden := hiddenRunes(line); hidden != "" {
				add(Flag{Path: f.Path, Line: i + 1, Kind: "不可见字符", Text: hidden})
			}
			for _, p := range patterns {
				if p.re.MatchString(line) {
					add(Flag{Path: f.Path, Line: i + 1, Kind: p.kind, Text: clip(strings.TrimSpace(line), 200)})
				}
			}
		}
		if dir := strings.SplitN(f.Path, "/", 2)[0]; dir == "scripts" || strings.HasSuffix(f.Path, ".sh") || strings.HasSuffix(f.Path, ".py") || strings.HasSuffix(f.Path, ".js") || strings.HasSuffix(f.Path, ".ps1") {
			add(Flag{Path: f.Path, Kind: "脚本", Text: "可执行的脚本：智能体可能照说明把它写进沙箱运行，审核时读一遍"})
		}
	}
	return flags
}

// hiddenRunes names the zero-width, bidirectional-control and tag characters
// in a line: text a person does not see but a model reads.
func hiddenRunes(line string) string {
	var found []string
	seen := map[rune]bool{}
	for _, r := range line {
		bad := (r >= 0x200B && r <= 0x200F) || (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) ||
			r == 0x2060 || r == 0xFEFF || (r >= 0xE0000 && r <= 0xE007F) || (unicode.Is(unicode.Cf, r) && r != 0x00AD)
		if bad && !seen[r] {
			seen[r] = true
			found = append(found, fmt.Sprintf("U+%04X", r))
		}
	}
	return strings.Join(found, " ")
}

func isMedia(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".ico", ".woff", ".woff2", ".ttf", ".otf", ".pdf":
		return true
	}
	return false
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
