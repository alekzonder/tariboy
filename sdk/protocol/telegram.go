package protocol

// TelegramCommand carries only arguments of a supported slash command.
type TelegramCommand struct {
	Command string         `json:"command"`
	Params  map[string]any `json:"params"`
}
