package golang

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/bitomia/realm/common"
	"github.com/bitomia/realm/common/dto"
)

func (c *Client) RunJob(job *common.Job, handle func(common.JobResult), arguments ...string) error {
	request := dto.JobRequest{
		Name:            job.Name,
		JobDriverConfig: job.Driver.Config(),
		Arguments:       arguments,
	}

	payload := new(bytes.Buffer)
	if err := json.NewEncoder(payload).Encode(request); err != nil {
		return err
	}

	resp, err := c.doStreamRequest("POST", job.Node.Url, "/jobs", payload)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	decoder := json.NewDecoder(resp.Body)
	for {
		var result common.JobResult
		if err := decoder.Decode(&result); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("failed to parse job result: %v", err)
		}
		handle(result)
	}
}

func (c *Client) runJobDependencies(load *common.Load, executed map[string]bool) error {
	for _, job := range load.DependsOnJobs {
		if executed[job.Name] {
			continue
		}
		executed[job.Name] = true

		var errs, stderr []string
		err := c.RunJob(job, func(result common.JobResult) {
			if result.Err != nil {
				errs = append(errs, *result.Err)
			}
			if result.Stderr != nil {
				stderr = append(stderr, *result.Stderr)
			}
		})
		if err != nil {
			return fmt.Errorf("job %s failed: %w", job.Name, err)
		}
		if len(errs) > 0 {
			return fmt.Errorf("job %s failed: %s", job.Name, strings.Join(append(stderr, errs...), "; "))
		}
	}
	return nil
}
