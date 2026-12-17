package commands

import (
	"errors"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/maintenance"
	"github.com/alekzonder/tariboy/internal/core/registry"
)

func requireMaintenance(c *dispatch.Ctx) (*maintenance.Service, error) {
	if c.Maintenance == nil {
		return nil, api.UserError{Code: "no_maintenance", Msg: "maintenance is not available"}
	}
	return c.Maintenance, nil
}

func maintenanceGet() dispatch.Command {
	return registry.WithResult[MaintenanceView](dispatch.Command{
		Path:    "maintenance.get",
		Summary: "Show database maintenance settings and the last run",
		HTTP:    &registry.HTTPRoute{Method: "GET", Path: "/api/maintenance"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			m, err := requireMaintenance(c)
			if err != nil {
				return nil, err
			}
			set, err := m.Settings()
			if err != nil {
				return nil, err
			}
			last, err := m.LastResult()
			if err != nil {
				return nil, err
			}
			return MaintenanceView{Settings: MaintenanceSettings(set), LastRun: newMaintenanceLastRun(last)}, nil
		},
	})
}

func maintenanceSet() dispatch.Command {
	return registry.WithResult[MaintenanceSettings](dispatch.Command{
		Path:    "maintenance.set",
		Summary: "Change database maintenance settings; unset flags keep their value",
		Args: []registry.Arg{
			{Name: "enabled", Flag: "enabled", Type: registry.Bool, Help: "run backup and cleanup every night"},
			{Name: "time", Flag: "time", Type: registry.String, Help: "nightly run time HH:MM, daemon host local time"},
			{Name: "keep-backups", Flag: "keep-backups", Type: registry.Int, Help: "number of database backups to keep (>= 1)"},
			{Name: "retention-days", Flag: "retention-days", Type: registry.Int, Help: "delete data older than N days (0 = keep everything, else >= 31)"},
			{Name: "chat-retention-days", Flag: "chat-retention-days", Type: registry.Int, Help: "delete chat history (all bus messages) older than N days (0 = follow retention-days)"},
			{Name: "compact", Flag: "compact", Type: registry.Bool, Help: "VACUUM the database after cleanup"},
			{Name: "compact-threshold-pct", Flag: "compact-threshold-pct", Type: registry.Int, Help: "VACUUM only when at least this percent of pages is free"},
		},
		HTTP: &registry.HTTPRoute{Method: "POST", Path: "/api/maintenance"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			m, err := requireMaintenance(c)
			if err != nil {
				return nil, err
			}
			set, err := m.Settings()
			if err != nil {
				return nil, err
			}
			if v, ok := p.OptBool("enabled"); ok {
				set.Enabled = v
			}
			if v, ok := p.OptBool("compact"); ok {
				set.Compact = v
			}
			if p.Has("time") {
				set.Time = p.String("time")
			}
			set.KeepBackups = p.IntOr("keep-backups", set.KeepBackups)
			set.RetentionDays = p.IntOr("retention-days", set.RetentionDays)
			set.ChatRetentionDays = p.IntOr("chat-retention-days", set.ChatRetentionDays)
			set.CompactThresholdPct = p.IntOr("compact-threshold-pct", set.CompactThresholdPct)
			if err := set.Validate(); err != nil {
				return nil, api.UserError{Code: "bad_value", Msg: err.Error()}
			}
			if err := m.SetSettings(set); err != nil {
				return nil, err
			}
			return MaintenanceSettings(set), nil
		},
	})
}

func maintenanceRun() dispatch.Command {
	return registry.WithResult[MaintenanceRun](dispatch.Command{
		Path:    "maintenance.run",
		Summary: "Back up the database, delete expired data, and compact it now",
		HTTP:    &registry.HTTPRoute{Method: "POST", Path: "/api/maintenance/run"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			m, err := requireMaintenance(c)
			if err != nil {
				return nil, err
			}
			res, err := m.Run()
			if errors.Is(err, maintenance.ErrBusy) {
				return nil, api.UserError{Code: "maintenance_busy", Msg: err.Error()}
			}
			if err != nil && res.StartedAt == "" {
				return nil, err
			}
			// A run that started reports its own error in the result.
			return MaintenanceRun(res), nil
		},
	})
}
