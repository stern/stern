package color

import fatihcolor "github.com/fatih/color"

var mode = "auto"

func SetMode(value string) { mode = value }

func New(attrs ...fatihcolor.Attribute) *fatihcolor.Color {
	c := fatihcolor.New(attrs...)
	switch mode {
	case "always":
		c.EnableColor()
	case "never":
		c.DisableColor()
	default:
		if fatihcolor.NoColor {
			c.DisableColor()
		} else {
			c.EnableColor()
		}
	}
	return c
}
