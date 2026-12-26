package theme

import (
	"embed"
	"io/fs"
)

//go:embed templates
var embedded embed.FS

var Templates, _ = fs.Sub(embedded, "templates")
