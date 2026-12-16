package schedule

import "github.com/alekzonder/tariboy/internal/recurrence"

type Cron = recurrence.Cron

func Parse(expr string) (Cron, error) { return recurrence.ParseCron(expr) }
