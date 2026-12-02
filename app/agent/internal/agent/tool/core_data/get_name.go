package core_data

import (
	"context"
	"cwxu-algo/app/common/contracts"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/volcengine/volcengine-go-sdk/service/arkruntime/model"
)

type GetNameByIdJson struct {
	UserId int `json:"userId"`
}

type GetNameById struct {
	users contracts.UserBridge
	core  contracts.AgentCoreBridge
}

func NewGetProfileById(users contracts.UserBridge, core contracts.AgentCoreBridge) *GetNameById {
	return &GetNameById{
		users: users,
		core:  core,
	}
}

func (c *GetNameById) Description() *model.Tool {
	return &model.Tool{
		Type: model.ToolTypeFunction,
		Function: &model.FunctionDefinition{
			Name:        "get_profile_by_user_id",
			Description: "根据用户id，获取用户资料包括姓名，邮箱等，将返回json",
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

func (c *GetNameById) AiInterface(jsonStr string) string {
	var req struct {
		UserId int `json:"userId"`
	}
	if err := json.Unmarshal([]byte(jsonStr), &req); err != nil {
		return "参数错误"
	}
	res, err := c.Handle(req.UserId)
	if err != nil {
		return "查询失败" + err.Error()
	}
	return res
}

func (c *GetNameById) Handle(userId int) (string, error) {
	if userId == 0 {
		return "用户id不可以为0", errors.New("用户id不可以为0")
	}
	if c == nil || c.users == nil {
		return "", errors.New("user 模块未就绪")
	}
	// 进程内直调 user 模块，替代旧的 grpc.DialInsecure。
	brief, err := c.users.GetUserBrief(context.Background(), int64(userId))
	if err != nil {
		log.Error(err)
		return "", err
	}
	spiders := make([]map[string]string, 0)
	if c.core != nil {
		accounts, err := c.core.GetUserSpiders(context.Background(), int64(userId))
		if err != nil {
			log.Errorf("GetUserSpiders failed: %v", err)
		} else {
			for _, account := range accounts {
				spiders = append(spiders, map[string]string{
					"platform": account.Platform,
					"username": account.Username,
				})
			}
		}
	}
	payload := map[string]any{
		"userId":       brief.UserID,
		"username":     brief.Username,
		"name":         brief.Name,
		"email":        brief.Email,
		"avatar":       brief.Avatar,
		"groupId":      brief.GroupID,
		"spiders":      spiders,
		"roleId":       brief.RoleID,
		"emailEnabled": brief.EmailEnabled,
	}
	respJson, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("用户id为%d的资料信息是%s", userId, respJson), nil
}
