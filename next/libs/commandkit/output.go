package commandkit

import "errors"

// Output selects fields from a list result or a list inside an object.
type Output struct {
	ListField string   `json:"list_field,omitempty"`
	Columns   []Column `json:"columns"`
}

type Column struct {
	Parent   string `json:"parent,omitempty"`
	Field    string `json:"field"`
	Title    string `json:"title,omitempty"`
	Format   string `json:"format,omitempty"`
	Verbose  bool   `json:"verbose,omitempty"`
	Truncate bool   `json:"truncate,omitempty"`
}

func WithOutput(o Output) Option {
	return option(func(c *Command) error { c.Output = &o; return nil })
}

func (o Output) validate() error {
	if o.ListField != "" && !keyPattern.MatchString(o.ListField) {
		return errors.New("invalid list field")
	}
	seen := map[string]bool{}
	visible := false
	for _, c := range o.Columns {
		key := c.Parent + "." + c.Field
		if (c.Parent != "" && !keyPattern.MatchString(c.Parent)) || !keyPattern.MatchString(c.Field) || seen[key] || !safeText(c.Title) || (c.Format != "" && c.Format != "running") {
			return errors.New("invalid output column")
		}
		seen[key] = true
		visible = visible || !c.Verbose
	}
	if !visible {
		return errors.New("missing default output columns")
	}
	return nil
}
