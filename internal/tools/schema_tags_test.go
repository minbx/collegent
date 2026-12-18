package tools

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/invopop/jsonschema"
)

// invopop/jsonschema splits the jsonschema tag on commas, so a description
// written there ends at its first comma and the model never sees the rest.
// Fifty-three tool parameters lost their second half that way (the wallet
// transfer's recipient, the acceptance criteria, the report fields…). A
// description with a comma belongs in jsonschema_description, read whole.
var (
	schemaTagRe   = regexp.MustCompile("jsonschema:\"([^\"]*)\"")
	schemaOptRe   = regexp.MustCompile(`^(required|nullable|uniqueItems|readOnly|writeOnly|[a-zA-Z_]+=)`)
	sourceRootRel = ".."
)

func TestNoSchemaDescriptionIsCutAtAComma(t *testing.T) {
	err := filepath.WalkDir(sourceRootRel, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
			return err
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(src), "\n") {
			for _, m := range schemaTagRe.FindAllStringSubmatch(line, -1) {
				_, desc, ok := strings.Cut(m[1], "description=")
				if !ok {
					continue
				}
				parts := strings.Split(desc, ",")
				if len(parts) > 1 && !(schemaOptRe.MatchString(parts[1]) && !strings.HasPrefix(parts[1], " ")) {
					t.Errorf("%s:%d: the model would see only %q; move the description to jsonschema_description",
						path, i+1, parts[0])
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// jsonschema_description is read whole, commas and all.
func TestSchemaDescriptionTagKeepsCommas(t *testing.T) {
	type in struct {
		To string `json:"to" jsonschema:"required" jsonschema_description:"Recipient: a 0x address, or a handle"`
	}
	r := &jsonschema.Reflector{DoNotReference: true}
	b, _ := json.Marshal(r.Reflect(&in{}).Properties.Value("to"))
	if !strings.Contains(string(b), "a 0x address, or a handle") {
		t.Fatalf("description cut: %s", b)
	}
}
