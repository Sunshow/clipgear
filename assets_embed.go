package clipgear

import (
	"embed"
	"io/fs"
)

//go:embed all:frontend/dist
var embeddedDist embed.FS

func FrontendDistFS() (fs.FS, error) {
	return fs.Sub(embeddedDist, "frontend/dist")
}
