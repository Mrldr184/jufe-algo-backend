package main

// cmd/roster-import 首次上线导入教务名单的过渡 CLI（spec §5.6）。
// 与后台 /v1/user/admin/roster/preview + commit 共用同一套 import service，行为一致。
//
// 用法：
//   go run ./cmd/roster-import -conf ./configs -kind admin -term 2026-1 -file roster.xlsx
//   go run ./cmd/roster-import -conf ./configs -kind elective -term 2026-1 -file elective.csv -mark-left
//
// -conf 与服务端一致（生产为 /opt/wust-algo/conf/server）；解析失败/重复学号整批拒绝，不写任何用户数据。

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"jufe-algo/app/common/conf"
	gormdata "jufe-algo/app/common/data/gorm"
	"jufe-algo/app/user"

	"github.com/go-kratos/kratos/v2/config"
	"github.com/go-kratos/kratos/v2/config/file"
	"github.com/go-kratos/kratos/v2/log"
)

func main() {
	kind := flag.String("kind", "", "名单类型：admin（行政班）或 elective（选班班）")
	term := flag.String("term", "", "学期，如 2026-1")
	fileName := flag.String("file", "", "名单文件路径（.xlsx 或 .csv）")
	markLeft := flag.Bool("mark-left", false, "名单消失者是否标离校（默认只标 absent，不动账号状态）")
	uploadedBy := flag.Int64("uploaded-by", 0, "上传者用户 ID（审计用，可为 0）")
	confPath := flag.String("conf", "./configs", "配置目录（与 cmd/server 相同）")
	flag.Parse()

	if *kind != "admin" && *kind != "elective" {
		log.Fatalf("参数错误：-kind 只能是 admin 或 elective")
	}
	if *term == "" || *fileName == "" {
		log.Fatalf("参数错误：-term 与 -file 必填")
	}
	if _, err := os.Stat(*fileName); err != nil {
		log.Fatalf("名单文件不存在：%v", err)
	}

	c := config.New(config.WithSource(file.NewSource(*confPath)))
	defer c.Close()
	if err := c.Load(); err != nil {
		log.Fatalf("加载配置失败(%s): %v", *confPath, err)
	}
	var bc conf.Bootstrap
	if err := c.Scan(&bc); err != nil {
		log.Fatalf("解析配置失败: %v", err)
	}
	if bc.Data == nil || bc.Data.Database == nil {
		log.Fatalf("配置缺失：data.database")
	}
	db := gormdata.InitGorm(bc.Data)
	sqlDB, err := db.DB()
	if err != nil {
		log.Fatalf("获取底层 sql.DB 失败: %v", err)
	}
	defer sqlDB.Close()

	result, err := user.ImportRosterFromFile(context.Background(), db, nil, user.RosterImportOptions{
		Kind:       *kind,
		Term:       *term,
		FilePath:   *fileName,
		MarkLeft:   *markLeft,
		UploadedBy: *uploadedBy,
	})
	if err != nil {
		log.Fatalf("导入失败：%v", err)
	}
	encoded, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		log.Fatalf("结果序列化失败：%v", err)
	}
	fmt.Println(string(encoded))
}
