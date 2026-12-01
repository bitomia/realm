package common

import "context"

type JobDriverID string

type JobDriverInfo struct {
	ID  JobDriverID
	New func(config any) (JobDriver, error)
}

type JobDriver interface {
	ID() JobDriverID

	Info() JobDriverInfo

	Run(ctx context.Context, w JobResultWriter, args ...string) error

	Config() JobDriverConfig
}
