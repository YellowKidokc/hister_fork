// SPDX-License-Identifier: AGPL-3.0-or-later

package model

import (
	"errors"

	"gorm.io/gorm"
)

// Collections are crawl jobs that the server runs in the background. They
// share the crawl tables, so they survive restarts and resume where they stopped.

// CreateCollection queues a new collection together with its first URLs.
func CreateCollection(job *CrawlJob, urls []string) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(job).Error; err != nil {
			return err
		}
		return insertCrawlURLs(tx, job.ID, urls, 0)
	})
}

// GetCollection returns the user's collection, or (nil, nil) when not found.
func GetCollection(id string, userID uint) (*CrawlJob, error) {
	job, err := GetCrawlJob(id)
	if job == nil || err != nil || job.Kind == "" || job.UserID != userID {
		return nil, err
	}
	return job, nil
}

// ListCollections returns the user's collections, newest first.
func ListCollections(userID uint) ([]*CrawlJob, error) {
	var jobs []*CrawlJob
	err := DB.Where("kind <> '' AND user_id = ?", userID).Order("created_at DESC, id").Find(&jobs).Error
	return jobs, err
}

// RequeueUnfinishedCollections queues collections that were running when the
// server stopped.
func RequeueUnfinishedCollections() error {
	return DB.Model(&CrawlJob{}).
		Where("kind <> '' AND status IN ?", []string{CrawlJobRunning, CrawlJobInterrupted}).
		Update("status", CrawlJobQueued).Error
}

// NextQueuedCollection returns the oldest queued collection, or (nil, nil).
func NextQueuedCollection() (*CrawlJob, error) {
	var job CrawlJob
	err := DB.Where("kind <> '' AND status = ?", CrawlJobQueued).Order("created_at, id").First(&job).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &job, nil
}

// SetCollectionStatus records the state of a collection and why it stopped.
func SetCollectionStatus(id, status, message string) error {
	return DB.Model(&CrawlJob{}).Where("id = ?", id).
		Updates(map[string]any{"status": status, "error": message}).Error
}

// SetCollectionRules replaces the stored traversal rules.
func SetCollectionRules(id, rules string) error {
	return DB.Model(&CrawlJob{}).Where("id = ?", id).Update("validator_rules", rules).Error
}

// RetryFailedCrawlURLs puts a job's failed URLs back in its queue.
func RetryFailedCrawlURLs(jobID string) error {
	return DB.Model(&CrawlURL{}).Where("job_id = ? AND status = ?", jobID, CrawlURLFailed).
		Updates(map[string]any{"status": CrawlURLPending, "error": "", "error_code": 0}).Error
}

// ListCrawlURLs returns up to limit rows with the given status, in crawl order.
// A limit of 0 returns all of them.
func ListCrawlURLs(jobID, status string, limit int) ([]CrawlURL, error) {
	q := DB.Where("job_id = ? AND status = ?", jobID, status).Order("id")
	if limit > 0 {
		q = q.Limit(limit)
	}
	var urls []CrawlURL
	err := q.Find(&urls).Error
	return urls, err
}
