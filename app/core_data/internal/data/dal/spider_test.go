package dal

import (
	"context"
	"jufe-algo/app/common/conf"
	"jufe-algo/app/core_data/internal/data"
	"os"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
)

func TestSpiderDal(t *testing.T) {
	if os.Getenv("RUN_INTEGRATION_TESTS") != "1" {
		t.Skip("set RUN_INTEGRATION_TESTS=1 to run external database integration test")
	}
	c := conf.Data{
		Database: &conf.Data_Database{
			Driver: "postgres",
			Source: "host=192.168.1.7 user=jufe password=jufe dbname=algo_core_data port=5432 sslmode=disable TimeZone=Asia/Shanghai",
		},
		Redis: &conf.Data_Redis{
			Addr:         "192.168.1.7:6379",
			Password:     "jufe",
			ReadTimeout:  &durationpb.Duration{Nanos: int32(2 * time.Second)},
			WriteTimeout: &durationpb.Duration{Nanos: int32(2 * time.Second)},
		},
	}
	d, _, _ := data.NewData(&c)
	dal := NewSpiderDal(d)
	r, err := dal.GetByUserId(context.Background(), 1, -1, 10)
	if err != nil {
		t.Fatal(err)
	}
	t.Log(r)
}
