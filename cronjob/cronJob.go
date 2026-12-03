package cronjob

import (
	"time"

	"github.com/robfig/cron/v3"
)

type CronJob struct {
	cron *cron.Cron
}

func NewCronJob() *CronJob {
	return &CronJob{}
}

func (c *CronJob) Start(loc *time.Location, trafficAge int) error {
	c.cron = cron.New(
		cron.WithLocation(loc),
		cron.WithSeconds(),
		cron.WithChain(
			cron.Recover(cron.DefaultLogger),
			cron.SkipIfStillRunning(cron.DefaultLogger),
		),
	)

	// Start stats job
	if _, err := c.cron.AddJob("@every 10s", NewStatsJob(trafficAge > 0)); err != nil {
		return err
	}
	// Start expiry job
	if _, err := c.cron.AddJob("@every 1m", NewDepleteJob()); err != nil {
		return err
	}
	// Start deleting old stats
	if trafficAge > 0 {
		if _, err := c.cron.AddJob("@daily", NewDelStatsJob(trafficAge)); err != nil {
			return err
		}
	}
	// Start core if it is not running
	if _, err := c.cron.AddJob("@every 5s", NewCheckCoreJob()); err != nil {
		return err
	}
	// Cluster: node heartbeat (+ dirty reconcile), traffic collection and
	// the hourly drift safety net.
	if _, err := c.cron.AddJob("@every 5s", NewNodesJob()); err != nil {
		return err
	}
	if _, err := c.cron.AddJob("@every 1m", NewNodeTrafficJob()); err != nil {
		return err
	}
	if _, err := c.cron.AddJob("@every 1h", NewNodeReconcileJob()); err != nil {
		return err
	}
	// database WAL checkpoint
	if _, err := c.cron.AddJob("@every 10m", NewWALCheckpointJob()); err != nil {
		return err
	}
	// auto-https: daily certificate renewal check (acme.sh --cron + hot reload)
	if _, err := c.cron.AddJob("0 17 3 * * *", NewCertRenewJob()); err != nil {
		return err
	}

	c.cron.Start()
	return nil
}

func (c *CronJob) Stop() {
	if c.cron != nil {
		ctx := c.cron.Stop()
		<-ctx.Done()
	}
}
