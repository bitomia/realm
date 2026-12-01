package api

import (
	"context"

	"github.com/bitomia/realm/common"
	"github.com/bitomia/realm/common/dto"
)

func RunJob(ctx context.Context, w common.JobResultWriter, request dto.JobRequest) error {
	driver, err := common.BuildJobDriver(request.JobDriverConfig)
	if err != nil {
		return err
	}
	if err := driver.Run(ctx, w, request.Arguments...); err != nil {
		return w.WriteError(err.Error())
	}
	return nil
}
