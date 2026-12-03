package service

import (
	"sort"
	"sync"
	"time"

	"github.com/felixbennettio/s-ui-next/database"
	"github.com/felixbennettio/s-ui-next/database/model"

	"gorm.io/gorm"
)

type onlines struct {
	Inbound  []string `json:"inbound,omitempty"`
	User     []string `json:"user,omitempty"`
	Outbound []string `json:"outbound,omitempty"`
}

var onlineResources = &onlines{}
var onlineResourcesM sync.RWMutex

type StatsService struct {
}

func (s *StatsService) SaveStats(enableTraffic bool) error {
	if corePtr == nil || !corePtr.IsRunning() {
		return nil
	}
	box := corePtr.GetInstance()
	if box == nil {
		return nil
	}
	st := box.StatsTracker()
	if st == nil {
		return nil
	}
	stats := st.GetStats()

	currentOnline := onlines{}

	if len(*stats) == 0 {
		onlineResourcesM.Lock()
		*onlineResources = currentOnline
		onlineResourcesM.Unlock()
		return nil
	}

	db := database.GetDB()
	tx := db.Begin()
	if tx.Error != nil {
		return tx.Error
	}
	defer tx.Rollback()

	for _, stat := range *stats {
		if stat.Resource == "user" {
			var err error
			if stat.Direction {
				err = tx.Model(model.Client{}).Where("name = ?", stat.Tag).
					UpdateColumn("up", gorm.Expr("up + ?", stat.Traffic)).Error
			} else {
				err = tx.Model(model.Client{}).Where("name = ?", stat.Tag).
					UpdateColumn("down", gorm.Expr("down + ?", stat.Traffic)).Error
			}
			if err != nil {
				return err
			}
		}
		if stat.Direction {
			switch stat.Resource {
			case "inbound":
				currentOnline.Inbound = append(currentOnline.Inbound, stat.Tag)
			case "outbound":
				currentOnline.Outbound = append(currentOnline.Outbound, stat.Tag)
			case "user":
				currentOnline.User = append(currentOnline.User, stat.Tag)
			}
		}
	}
	if err := addInboundTraffic(tx, *stats); err != nil {
		return err
	}
	if enableTraffic {
		if err := tx.Create(stats).Error; err != nil {
			return err
		}
	}
	if err := tx.Commit().Error; err != nil {
		return err
	}
	onlineResourcesM.Lock()
	*onlineResources = currentOnline
	onlineResourcesM.Unlock()
	return nil
}

func (s *StatsService) GetStats(resource string, tag string, limit int) ([]model.Stats, error) {
	var err error
	var result []model.Stats

	if limit <= 0 {
		limit = 1
	}
	currentTime := time.Now().Unix()
	timeDiff := currentTime - (int64(limit) * 3600)

	db := database.GetDB()
	if resource == "endpoint" {
		var combined []model.Stats
		for _, res := range []string{"inbound", "outbound"} {
			var part []model.Stats
			err = db.Model(model.Stats{}).Where("resource = ? AND tag = ? AND date_time > ?", res, tag, timeDiff).Scan(&part).Error
			if err != nil {
				return nil, err
			}
			combined = append(combined, s.downsampleStats(part, 60)...)
		}
		sort.SliceStable(combined, func(i, j int) bool { return combined[i].DateTime < combined[j].DateTime })
		return combined, nil
	}
	err = db.Model(model.Stats{}).Where("resource = ? AND tag = ? AND date_time > ?", resource, tag, timeDiff).Scan(&result).Error
	if err != nil {
		return nil, err
	}

	result = s.downsampleStats(result, 60) // 60 rows for 30 buckets
	return result, nil
}

// downsampleStats reduces stats to maxRows rows.
// Each bucket outputs two rows (direction false and true) with summed Traffic.
func (s *StatsService) downsampleStats(stats []model.Stats, maxRows int) []model.Stats {
	if len(stats) <= maxRows {
		return stats
	}
	numBuckets := int(maxRows / 2)
	sort.Slice(stats, func(i, j int) bool { return stats[i].DateTime < stats[j].DateTime })
	timeMin, timeMax := stats[0].DateTime, stats[len(stats)-1].DateTime
	bucketSpan := (timeMax - timeMin) / int64(numBuckets)
	if bucketSpan == 0 {
		bucketSpan = 1
	}
	downsampled := make([]model.Stats, 0, maxRows)
	for i := 0; i < numBuckets; i++ {
		bucketStart := timeMin + int64(i)*bucketSpan
		bucketEnd := timeMin + int64(i+1)*bucketSpan
		if i == numBuckets-1 {
			bucketEnd = timeMax + 1
		}
		for _, dir := range []bool{false, true} {
			var sum int64
			for _, r := range stats {
				if r.DateTime >= bucketStart && r.DateTime < bucketEnd && r.Direction == dir {
					sum += r.Traffic
				}
			}
			downsampled = append(downsampled, model.Stats{
				DateTime:  bucketStart,
				Resource:  stats[0].Resource,
				Tag:       stats[0].Tag,
				Direction: dir,
				Traffic:   sum,
			})
		}
	}
	return downsampled
}

func (s *StatsService) GetOnlines() (onlines, error) {
	onlineResourcesM.RLock()
	defer onlineResourcesM.RUnlock()
	return onlines{
		Inbound:  append([]string(nil), onlineResources.Inbound...),
		User:     append([]string(nil), onlineResources.User...),
		Outbound: append([]string(nil), onlineResources.Outbound...),
	}, nil
}
func (s *StatsService) DelOldStats(days int) error {
	if days <= 0 {
		return nil
	}
	oldTime := time.Now().AddDate(0, 0, -(days)).Unix()
	db := database.GetDB()
	return db.Where("date_time < ?", oldTime).Delete(model.Stats{}).Error
}

// addInboundTraffic advances the per-inbound counters the inbound traffic cap
// is judged against (ported from shenaba/2s-ui #289): summed per tag and
// direction, then one UPDATE each. By tag among the local inbounds only: a
// replica never runs here, and a tag with no row (deleted since the drain)
// updates nothing.
func addInboundTraffic(tx *gorm.DB, stats []model.Stats) error {
	type traffic struct{ up, down int64 }
	inboundTraffic := map[string]*traffic{}
	for _, stat := range stats {
		if stat.Resource != "inbound" {
			continue
		}
		t, ok := inboundTraffic[stat.Tag]
		if !ok {
			t = &traffic{}
			inboundTraffic[stat.Tag] = t
		}
		if stat.Direction {
			t.up += stat.Traffic
		} else {
			t.down += stat.Traffic
		}
	}
	for tag, t := range inboundTraffic {
		update := map[string]interface{}{}
		if t.up > 0 {
			update["up"] = gorm.Expr("up + ?", t.up)
		}
		if t.down > 0 {
			update["down"] = gorm.Expr("down + ?", t.down)
		}
		if len(update) == 0 {
			continue
		}
		if err := tx.Model(model.Inbound{}).Where("tag = ? AND node_id IS NULL", tag).UpdateColumns(update).Error; err != nil {
			return err
		}
	}
	return nil
}
