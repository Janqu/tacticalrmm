package httpapi

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestSetupDeviceLimitConcurrentPostgres(t *testing.T) {
	dsn := os.Getenv("TRMM_WOL_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("set TRMM_WOL_TEST_POSTGRES to a disposable local PostgreSQL")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(8)
	schema := fmt.Sprintf("setup_devices_test_%d", time.Now().UnixNano())
	if err := db.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Exec("DROP SCHEMA " + schema + " CASCADE").Error; err != nil {
			t.Error(err)
		}
	}()
	transaction := func(work func(*gorm.DB) error) error {
		return db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("SET LOCAL search_path TO " + schema).Error; err != nil {
				return err
			}
			return work(tx)
		})
	}
	err = transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("CREATE TABLE accounts_user(id bigint PRIMARY KEY); INSERT INTO accounts_user VALUES(9)").Error; err != nil {
			return err
		}
		initial, err := os.ReadFile("../../migrations/047_agent_setup.sql")
		if err != nil {
			return err
		}
		if err := tx.Exec(string(initial)).Error; err != nil {
			return err
		}
		if err := tx.Exec(`INSERT INTO qdt_agent_setup(id_hash,user_id,scope,expires_at,consumed_at)
 VALUES(?,9,'{}',NOW()+interval '1 hour',NOW()),(?,9,'{}',NOW()+interval '1 hour',NULL)`, strings.Repeat("a", 64), strings.Repeat("b", 64)).Error; err != nil {
			return err
		}
		migration, err := os.ReadFile("../../migrations/050_agent_setup_devices.sql")
		if err != nil {
			return err
		}
		for range 2 {
			if err := tx.Exec(string(migration)).Error; err != nil {
				return err
			}
		}
		var preserved int64
		if err := tx.Raw(`SELECT count(*) FROM qdt_agent_setup WHERE max_devices=1 AND
 ((consumed_at IS NOT NULL AND used_devices=1) OR (consumed_at IS NULL AND used_devices=0))`).Scan(&preserved).Error; err != nil {
			return err
		}
		if preserved != 2 {
			return fmt.Errorf("migration changed legacy grant availability")
		}
		return tx.Exec(`INSERT INTO qdt_agent_setup(id_hash,user_id,scope,expires_at,max_devices)
 VALUES(?,9,'{}',NOW()+interval '1 hour',7)`, strings.Repeat("c", 64)).Error
	})
	if err != nil {
		t.Fatal(err)
	}
	var successes atomic.Int64
	var workers sync.WaitGroup
	failures := make(chan error, 32)
	start := make(chan struct{})
	for range 32 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			err := transaction(func(tx *gorm.DB) error { return consumeSetupGrant(tx, strings.Repeat("c", 64), 9) })
			if err == nil {
				successes.Add(1)
				return
			}
			var denied *fiber.Error
			if !errors.As(err, &denied) || denied.Code != 403 {
				failures <- err
			}
		}()
	}
	close(start)
	workers.Wait()
	close(failures)
	for err := range failures {
		t.Error(err)
	}
	if successes.Load() != 7 {
		t.Fatalf("parallel installs consumed %d slots, want 7", successes.Load())
	}
	if err := transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Table("qdt_agent_setup").Where("id_hash=? AND used_devices=7 AND consumed_at IS NOT NULL", strings.Repeat("c", 64)).Count(&count).Error; err != nil {
			return err
		}
		if count != 1 {
			return fmt.Errorf("exhausted grant has incorrect counters")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
