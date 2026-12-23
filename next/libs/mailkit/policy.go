package mailkit

import (
	"errors"
	"time"
)

type Policy struct {
	MaxQueueSize       int           `yaml:"max_queue_size" json:"max_queue_size"`
	MaxMessageSize     int64         `yaml:"-" json:"max_message_size"`
	BatchSize          int           `yaml:"batch_size" json:"batch_size"`
	MaxBatchSize       int64         `yaml:"-" json:"max_batch_size"`
	PageSize           int           `yaml:"page_size" json:"page_size"`
	MaxResultSize      int64         `yaml:"-" json:"max_result_size"`
	MaxAttempts        int           `yaml:"max_attempts" json:"max_attempts"`
	RetryDelay         time.Duration `yaml:"retry_delay" json:"retry_delay"`
	ErrorMaxAttempts   int           `yaml:"error_max_attempts" json:"error_max_attempts"`
	ErrorRetryDelay    time.Duration `yaml:"error_retry_delay" json:"error_retry_delay"`
	ErrorRetryMaxDelay time.Duration `yaml:"error_retry_max_delay" json:"error_retry_max_delay"`
}

func DefaultPolicy() Policy {
	return Policy{
		MaxQueueSize: 100, MaxMessageSize: 32 << 10, BatchSize: 10, MaxBatchSize: 64 << 10,
		PageSize: 100, MaxResultSize: 768 << 10,
		MaxAttempts: 5, RetryDelay: 30 * time.Second,
		ErrorMaxAttempts: 20, ErrorRetryDelay: time.Minute, ErrorRetryMaxDelay: 30 * time.Minute,
	}
}

func (p Policy) Validate() error {
	switch {
	case p.MaxQueueSize <= 0 || p.BatchSize <= 0 || p.PageSize <= 0:
		return errors.New("mail queue, batch and page counts must be positive")
	case p.MaxMessageSize <= 0 || p.MaxBatchSize < p.MaxMessageSize:
		return errors.New("mail.max_message_size must be positive and fit mail.max_batch_size")
	case p.MaxResultSize <= 1024 || p.MaxMessageSize > p.MaxResultSize-1024:
		return errors.New("mail.max_result_size must allow max_message_size plus 1 KiB reserve")
	case p.MaxAttempts <= 0 || p.ErrorMaxAttempts <= 0 || p.RetryDelay <= 0 || p.ErrorRetryDelay <= 0 || p.ErrorRetryMaxDelay < p.ErrorRetryDelay:
		return errors.New("mail attempts and delays must be positive and error_retry_delay must fit error_retry_max_delay")
	}
	return nil
}
