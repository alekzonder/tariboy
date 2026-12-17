package config

import (
	"errors"
	"math"
	"time"

	"github.com/alekzonder/tariboy/next/libs/operationkit"
)

type Operations struct {
	Retention struct {
		HistoryDays         int    `yaml:"history_days" json:"history_days"`
		LogsDays            int    `yaml:"logs_days" json:"logs_days"`
		LogsMaxSize         string `yaml:"logs_max_size" json:"logs_max_size"`
		OperationMaxLogSize string `yaml:"operation_max_log_size" json:"operation_max_log_size"`
	} `yaml:"retention" json:"retention"`
}

func (o Operations) Policy() (operationkit.Policy, error) {
	r := o.Retention
	const day = 24 * time.Hour
	for _, days := range []int{r.HistoryDays, r.LogsDays} {
		if days < 0 || days > int(math.MaxInt64/day) {
			return operationkit.Policy{}, errors.New("invalid operation retention days")
		}
	}
	p := operationkit.Policy{HistoryAge: time.Duration(r.HistoryDays) * day, LogsAge: time.Duration(r.LogsDays) * day}
	var err error
	p.MaxBytes, err = byteSize(r.LogsMaxSize, "operations.retention.logs_max_size")
	if err != nil {
		return operationkit.Policy{}, err
	}
	p.OperationBytes, err = byteSize(r.OperationMaxLogSize, "operations.retention.operation_max_log_size")
	return p, err
}
