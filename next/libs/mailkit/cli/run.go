// Package cli provides the tmail entry point for an authenticated host.
package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"

	mail "github.com/alekzonder/tariboy/next/libs/mailkit"
)

const usage = `tmail [--json] COMMAND
  current          Show letters assigned to this iteration with next steps
  ack ID           Confirm a notice or incoming reply without sending mail
  inbox [--after ID]
  sent [--after ID]
  thread [--after ID] ID
  read ID
  reply ID TEXT
  send --to ADDRESS[,ADDRESS] --text TEXT [--subject SUBJECT] [--key KEY] [--notice | --deadline RFC3339]
Start with tmail current. Viewing letters leaves them unread.
Reply once to every pending request before its deadline. Use ack for notices
and incoming replies. Unhandled mail can wake you again.
Use inbox for history, including read and closed letters. Pass the last ID
to --after to fetch another page. TEXT may be - for standard input.
Example: tmail reply 42 "Tests passed"`

func Run(ctx context.Context, c mail.Client, args []string, in io.Reader, out, stderr io.Writer, getenv func(string) string) int {
	asJSON := getenv("TMAIL_FORMAT") == "json"
	if len(args) > 0 && args[0] == "--json" {
		asJSON = true
		args = args[1:]
	}
	if len(args) == 0 || args[0] == "--help" || args[0] == "help" {
		fmt.Fprintln(out, usage)
		return 0
	}
	cmd := args[0]
	flags := flag.NewFlagSet(cmd, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var list mail.ListParams
	var send mail.SendParams
	var to, deadline string
	switch cmd {
	case "send":
		flags.StringVar(&to, "to", "", "")
		flags.StringVar(&send.Text, "text", "", "")
		flags.StringVar(&send.Subject, "subject", "", "")
		flags.StringVar(&send.Key, "key", "", "")
		flags.BoolVar(&send.Notice, "notice", false, "")
		flags.StringVar(&deadline, "deadline", "", "")
	case "inbox", "sent", "thread":
		flags.Int64Var(&list.After, "after", 0, "")
		list.Sent = cmd == "sent"
	case "read", "reply", "ack", "current":
	default:
		fmt.Fprintln(stderr, usage)
		return 2
	}
	err := flags.Parse(args[1:])
	if err == flag.ErrHelp {
		fmt.Fprintln(out, usage)
		return 0
	}
	if err != nil || list.After < 0 || flags.NArg() != map[string]int{"ack": 1, "thread": 1, "read": 1, "reply": 2}[cmd] {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	var id int64
	if flags.NArg() > 0 {
		id, err = strconv.ParseInt(flags.Arg(0), 10, 64)
		if err != nil || id <= 0 {
			fmt.Fprintln(stderr, "expected positive id")
			return 2
		}
	}
	var result any
	switch cmd {
	case "send":
		if err := parseDelivery(&send, to, deadline); err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
		send.Text, err = body(in, send.Text)
		if err == nil {
			result, err = c.Send(ctx, send)
		}
	case "reply":
		var text string
		text, err = body(in, flags.Arg(1))
		if err == nil {
			result, err = c.Reply(ctx, mail.ReplyParams{ID: id, Text: text})
		}
	case "current":
		result, err = c.Current(ctx)
	case "ack":
		result, err = c.Ack(ctx, id)
	case "read":
		result, err = c.Read(ctx, id)
	default:
		list.Thread = id
		result, err = c.List(ctx, list)
	}
	return output(out, stderr, result, err, cmd, asJSON)
}

func output(out, stderr io.Writer, result any, err error, cmd string, asJSON bool) int {
	if err == nil {
		if cmd == "current" && !asJSON {
			err = renderCurrent(out, result.([]mail.Letter))
		} else {
			err = render(out, result, asJSON)
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, safe(err.Error()))
		return 1
	}
	return 0
}

func parseDelivery(send *mail.SendParams, to, deadline string) error {
	send.To = strings.Split(to, ",")
	for _, a := range send.To {
		if !mail.ValidAddress(a) {
			return fmt.Errorf("invalid recipient")
		}
	}
	if deadline != "" {
		at, err := time.Parse(time.RFC3339Nano, deadline)
		if err != nil || send.Notice {
			return fmt.Errorf("expected RFC3339 deadline for request")
		}
		send.Deadline = &at
	}
	return nil
}

func body(in io.Reader, text string) (string, error) {
	if text == "-" {
		b, err := io.ReadAll(io.LimitReader(in, 1<<20+1))
		if err != nil {
			return "", err
		}
		if len(b) > 1<<20 {
			return "", fmt.Errorf("stdin exceeds 1 MiB")
		}
		text = string(b)
	}
	if strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("text required")
	}
	return text, nil
}

func render(out io.Writer, result any, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(out).Encode(result)
	}
	letters, ok := result.([]mail.Letter)
	if !ok {
		letters = []mail.Letter{result.(mail.Letter)}
	}
	for _, l := range letters {
		if _, err := fmt.Fprintf(out, "%d %s -> %s [%s] %s\n%s\n", l.ID, safe(l.From), safe(l.To), safe(l.Status), safe(l.Subject), safe(l.Text)); err != nil {
			return err
		}
	}
	return nil
}

func safe(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return '�'
		}
		return r
	}, text)
}

func renderCurrent(out io.Writer, letters []mail.Letter) error {
	if len(letters) == 0 {
		_, err := fmt.Fprintln(out, "No mail assigned to this iteration.")
		return err
	}
	for _, l := range letters {
		action := "Already handled or closed. No action required."
		switch {
		case l.Status == "pending":
			action = fmt.Sprintf("Reply once with tmail reply %d TEXT", l.ID)
			if l.Deadline != nil {
				action += " before " + l.Deadline.Format(time.RFC3339)
			}
		case l.Status == "notice" && !l.Read:
			action = fmt.Sprintf("After processing, run tmail ack %d", l.ID)
		}
		if _, err := fmt.Fprintf(out, "%d %s [%s] %q\nMessage: %q\n%s\n\n", l.ID, safe(l.From), l.Status, l.Subject, l.Text, action); err != nil {
			return err
		}
	}
	return nil
}
