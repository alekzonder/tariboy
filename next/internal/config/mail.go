package config

import (
	"errors"

	"github.com/alekzonder/tariboy/next/libs/mailkit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

type Mail struct {
	mailkit.Policy `yaml:",inline"`
	Message        string `yaml:"max_message_size" json:"-"`
	Batch          string `yaml:"max_batch_size" json:"-"`
	Result         string `yaml:"max_result_size" json:"-"`
}

func (m *Mail) resolve() error {
	for _, field := range []struct {
		name, value string
		size        *int64
	}{
		{"max_message_size", m.Message, &m.MaxMessageSize},
		{"max_batch_size", m.Batch, &m.MaxBatchSize},
		{"max_result_size", m.Result, &m.MaxResultSize},
	} {
		if field.value != "" {
			n, err := byteSize(field.value, "mail."+field.name)
			if err != nil {
				return err
			}
			*field.size = n
		}
	}
	if m.MaxResultSize > rpckit.MaxMessageSize-1024 {
		return errors.New("mail.max_result_size must leave 1 KiB for the RPC envelope")
	}
	return m.Validate()
}
