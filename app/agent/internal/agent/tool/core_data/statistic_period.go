package core_data

import (
	"context"
	"cwxu-algo/api/core/v1/statistic"
	"cwxu-algo/app/common/contracts"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/volcengine/volcengine-go-sdk/service/arkruntime/model"
)

type StatisticPeriodParams struct {
	UserId int `json:"userId"`
}

type StatisticPeriod struct {
	core contracts.AgentCoreBridge
}

func NewStatisticPeriod(core contracts.AgentCoreBridge) *StatisticPeriod {
	return &StatisticPeriod{
		core: core,
	}
}

func (c *StatisticPeriod) Description() *model.Tool {
	return &model.Tool{
		Type: model.ToolTypeFunction,
		Function: &model.FunctionDefinition{
			Name:        "statistic_period",
			Description: "获取指定用户id的各时间段统计数据，包括今日、本周、上周、本月、上月、本年、去年和总数的AC记录以及全部提交记录",
			Parameters: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"userId": map[string]interface{}{
						"type":        "integer",
						"description": "用户id",
					},
				},
			},
		},
	}
}

func (c *StatisticPeriod) AiInterface(jsonStr string) string {
	spp := StatisticPeriodParams{}
	if err := json.Unmarshal([]byte(jsonStr), &spp); err != nil {
		return "参数错误"
	}
	res, err := c.Handle(spp.UserId)
	if err != nil {
		return "查询失败" + err.Error()
	}
	return res
}

func (c *StatisticPeriod) Handle(userId int) (string, error) {
	if c == nil || c.core == nil {
		return "", errors.New("core_data 模块未就绪")
	}
	// 进程内直调 core_data 统计服务，替代旧的 grpc.DialInsecure。
	res, err := c.core.PeriodCount(
		context.Background(),
		&statistic.PeriodCountReq{UserId: int64(userId)},
	)
	if err != nil {
		log.Error(err)
		return "", err
	}
	respJson, err := json.Marshal(res)
	if err != nil {
		log.Error(err)
		return "", err
	}
	return fmt.Sprintf("用户id为%d的统计数据如下%s", userId, string(respJson)), nil
}
