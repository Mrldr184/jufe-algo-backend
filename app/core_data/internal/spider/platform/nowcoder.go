package platform

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"jufe-algo/app/core_data/internal/data/model"
	"jufe-algo/app/core_data/internal/spider"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/go-kratos/kratos/v2/log"
)

type Submission struct {
	RunID      string
	ProblemID  string
	Problem    string
	Result     string
	Score      string
	TimeMS     string
	MemoryKB   string
	CodeLen    string
	Language   string
	SubmitTime string
}
type NewNowCoder struct{}

var nowCoderProblemPathRe = regexp.MustCompile(`/acm/problem/([^/?#]+)`)
var nowCoderNumericUserIDRe = regexp.MustCompile(`^\d+$`)

// 牛客相关 URL 提为包级变量，单测可用 httptest 替换，避免真的联网。
var (
	nowCoderProfileURLFormat  = "https://ac.nowcoder.com/acm/contest/profile/%s/practice-coding?pageSize=100&page=%d"
	nowCoderTrainingAPIURL    = "https://gw-c.nowcoder.com/api/sparta/user/question-training/submission-history"
	nowCoderContestHistoryURL = "https://ac.nowcoder.com/acm-heavy/acm/contest/profile/contest-joined-history"
)

func normalizeNowCoderProblem(problemID, title string) string {
	problemID = strings.TrimSpace(problemID)
	title = strings.TrimSpace(title)
	if problemID == "" {
		return title
	}
	if title == "" {
		return problemID
	}
	return problemID + " " + title
}

func extractNowCoderProblemID(problemCell *goquery.Selection) string {
	href, ok := problemCell.Find("a").First().Attr("href")
	if !ok {
		return ""
	}
	matches := nowCoderProblemPathRe.FindStringSubmatch(href)
	if len(matches) < 2 {
		return ""
	}
	return matches[1]
}

// getSubLogResp 获取submissionLog信息（统一使用带 30s 超时的 client，禁止 http.Get）。
func getSubLogResp(client *http.Client, url string) (*goquery.Document, error) {
	// 发起 Get 请求
	resp, err := client.Get(url)
	if err != nil {
		return nil, fmt.Errorf("发起http请求失败: %s", err.Error())
	}
	defer resp.Body.Close()
	// 校验状态码
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("请求响应码错误 %d, %s", resp.StatusCode, string(body))
	}
	doc, err := goquery.NewDocumentFromReader(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("解析html失败")
	}
	return doc, nil
}

// analysisSubs 解析submission
func analysisSubs(doc *goquery.Document) []Submission {
	var subs []Submission
	doc.Find("table.table-hover tbody tr").Each(func(i int, tr *goquery.Selection) {
		tds := tr.Find("td")
		if tds.Length() < 9 {
			return
		}
		problemCell := tds.Eq(1)
		sub := Submission{
			RunID:      strings.TrimSpace(tds.Eq(0).Text()),
			ProblemID:  extractNowCoderProblemID(problemCell),
			Problem:    strings.TrimSpace(problemCell.Text()),
			Result:     strings.TrimSpace(tds.Eq(2).Text()),
			Score:      strings.TrimSpace(tds.Eq(3).Text()),
			TimeMS:     strings.TrimSpace(tds.Eq(4).Text()),
			MemoryKB:   strings.TrimSpace(tds.Eq(5).Text()),
			CodeLen:    strings.TrimSpace(tds.Eq(6).Text()),
			Language:   strings.TrimSpace(tds.Eq(7).Text()),
			SubmitTime: strings.TrimSpace(tds.Eq(8).Text()),
		}
		subs = append(subs, sub)
	})
	return subs
}

func (nc NewNowCoder) fetchSub(userId int64, username string, needAll bool) ([]model.SubmitLog, error) {
	if !nowCoderNumericUserIDRe.MatchString(username) {
		return nil, nil
	}
	// ===== record 定义（必须是命名类型）=====
	type Record struct {
		Problem struct {
			QuestionNum string `json:"questionNum"`
			Title       string `json:"title"`
		} `json:"problem"`
		Submission struct {
			ID          int64 `json:"id"`
			CreatedDate int64 `json:"createdDate"`
		} `json:"submission"`
		Language string `json:"language"`
		Status   struct {
			Desc string `json:"desc"`
		} `json:"status"`
	}

	type Resp struct {
		Success bool `json:"success"`
		Data    struct {
			TotalPage int      `json:"totalPage"`
			Records   []Record `json:"records"`
		} `json:"data"`
	}

	pageSize := 50
	limit := 150
	if needAll {
		limit = math.MaxInt
	}

	client := spider.NewHTTPClient(nil)

	doReq := func(page int) (*Resp, error) {
		body, err := json.Marshal(map[string]interface{}{
			"pageNo":   page,
			"pageSize": pageSize,
			"userId":   username,
		})
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequest(http.MethodPost, nowCoderTrainingAPIURL, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")

		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body)
			return nil, fmt.Errorf("nowcoder training api http %d: %s", resp.StatusCode, string(body))
		}

		bs, err := io.ReadAll(resp.Body)
		if err != nil {
			return nil, err
		}

		var r Resp
		if err := json.Unmarshal(bs, &r); err != nil {
			return nil, err
		}
		if !r.Success {
			return nil, fmt.Errorf("nowcoder training api success=false page=%d", page)
		}
		return &r, nil
	}

	result := make([]model.SubmitLog, 0)

	handle := func(records []Record) bool {
		for _, it := range records {
			result = append(result, model.SubmitLog{
				UserID:      userId,
				Platform:    spider.NowCoder,
				SubmitID:    strconv.FormatInt(it.Submission.ID, 10),
				ContestID:   "main|" + username,
				ProblemName: normalizeNowCoderProblem(it.Problem.QuestionNum, it.Problem.Title),
				Language:    it.Language,
				RawStatus:   it.Status.Desc,
				Time:        time.Unix(it.Submission.CreatedDate/1000, 0),
			})
			if len(result) >= limit {
				return false
			}
		}
		return true
	}

	// ===== 第 1 页 =====
	first, err := doReq(1)
	if err != nil {
		return nil, err
	}

	totalPage := first.Data.TotalPage
	if !handle(first.Data.Records) {
		return result, nil
	}

	// ===== 后续分页 =====
	for page := 2; page <= totalPage; page++ {
		r, err := doReq(page)
		if err != nil {
			return nil, err
		}
		if len(r.Data.Records) == 0 {
			break
		}
		if !handle(r.Data.Records) {
			break
		}
	}
	return result, nil
}

func (nc NewNowCoder) FetchSubmitLog(userId int64, username string, needAll bool) ([]model.SubmitLog, error) {
	username = strings.TrimSpace(username)
	if username == "" {
		return nil, fmt.Errorf("NowCoder 用户 ID 不能为空")
	}
	client := spider.NewHTTPClient(nil)
	profileURL := fmt.Sprintf(nowCoderProfileURLFormat, url.QueryEscape(username), 1)
	doc, err := getSubLogResp(client, profileURL)
	if err != nil {
		return nil, err
	}
	totalSubmit := ""
	doc.Find(".my-state-item").Each(func(i int, s *goquery.Selection) {
		label := strings.TrimSpace(s.Find("span").Text())
		if label == "次提交" {
			totalSubmit = strings.TrimSpace(s.Find(".state-num").Text())
		}
	})
	totalS, _ := strconv.Atoi(totalSubmit)
	// 先把当前这些数据怼进来
	var subs []Submission
	subs = append(subs, analysisSubs(doc)...)
	if needAll {
		// 再获取其他页的数据
		totPage := 0
		if totalS > 0 {
			totPage = (totalS + 99) / 100
		}
		if totPage == 0 && len(subs) == 100 {
			totPage = 10000
		}
		for i := 2; i <= totPage; i++ {
			pageURL := fmt.Sprintf(nowCoderProfileURLFormat, url.QueryEscape(username), i)
			doc, err := getSubLogResp(client, pageURL)
			if err != nil {
				return nil, err
			}
			pageSubs := analysisSubs(doc)
			if len(pageSubs) == 0 {
				break
			}
			subs = append(subs, pageSubs...)
		}
	}

	// 单行时间解析失败只跳过该行并计数，不允许丢掉整批（SPIDER-04）
	loc, locErr := time.LoadLocation("Asia/Shanghai")
	if locErr != nil {
		loc = time.FixedZone("CST", 8*3600)
	}
	res := make([]model.SubmitLog, 0, len(subs))
	skipped := 0
	for _, v := range subs {
		timeParse, err := time.ParseInLocation("2006-01-02 15:04:05", v.SubmitTime, loc)
		if err != nil {
			skipped++
			log.Warnf("NowCoder 提交时间解析失败，已跳过该行: runID=%s", v.RunID)
			continue
		}
		res = append(res, model.SubmitLog{
			UserID:      userId,
			Platform:    spider.NowCoder,
			SubmitID:    v.RunID,
			ContestID:   "",
			ProblemName: normalizeNowCoderProblem(v.ProblemID, v.Problem),
			Language:    v.Language,
			RawStatus:   v.Result,
			Time:        timeParse,
		})
	}
	// 原始抓取非空但全部解析失败：显式报错，不能静默当成"没有提交"
	if len(subs) > 0 && len(res) == 0 {
		return nil, fmt.Errorf("NowCoder 抓取到 %d 条提交记录但提交时间全部解析失败，请检查页面结构是否变更", len(subs))
	}
	if skipped > 0 {
		log.Warnf("NowCoder 抓取完成，跳过 %d 条无法解析的提交记录: user=%s", skipped, username)
	}
	trainingLogs, err := nc.fetchSub(userId, username, needAll)
	if err != nil {
		return nil, err
	}
	res = append(res, trainingLogs...)
	return res, nil
}

// ContestHistoryItem 比赛记录项
type ContestHistoryItem struct {
	ContestId   json.Number `json:"contestId"`     // 比赛ID
	ContestName string      `json:"contestName"`   // 比赛名称
	Rank        int         `json:"rank"`          // 排名
	TotalCount  int         `json:"problemCount"`  // 总题数
	AcCount     int         `json:"acceptedCount"` // 过题数
	Rating      json.Number `json:"rating"`        // 评分
	ChangeValue json.Number `json:"changeValue"`   // 分数变化值
	StartTime   json.Number `json:"startTime"`     // 开始时间戳（毫秒）
	EndTime     json.Number `json:"endTime"`       // 结束时间戳（毫秒）
	ColorLevel  json.Number `json:"colorLevel"`    // 颜色等级
}

// ContestHistoryPageInfo 分页信息
type ContestHistoryPageInfo struct {
	PageCount    int `json:"pageCount"`
	PageSize     int `json:"pageSize"`
	ElementCount int `json:"elementCount"`
	TotalCount   int `json:"totalCount"`
	PageCurrent  int `json:"pageCurrent"`
}

// ContestHistoryData 响应数据
type ContestHistoryData struct {
	DataList  []ContestHistoryItem   `json:"dataList"`
	PageInfo  ContestHistoryPageInfo `json:"pageInfo"`
	BasicInfo map[string]interface{} `json:"basicInfo"`
}

// ResponseContest 外层响应结构体
type ResponseContest struct {
	Msg  string             `json:"msg"`  // 响应信息
	Code int                `json:"code"` // 响应码
	Data ContestHistoryData `json:"data"` // 比赛记录数据
}

// FetchContestLog 获取比赛日志
func (nc NewNowCoder) FetchContestLog(userId int64, username string, needAll bool) ([]model.ContestLog, error) {
	result := make([]model.ContestLog, 0)
	client := spider.NewHTTPClient(nil)

	page := 1

	for {
		contestURL := fmt.Sprintf("%s?token=&uid=%s&page=%d&onlyJoinedFilter=true&searchContestName=&onlyRatingFilter=false&contestEndFilter=true",
			nowCoderContestHistoryURL, username, page)

		resp, err := client.Get(contestURL)
		if err != nil {
			return nil, err
		}
		respData, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("nowcoder contest api http %d", resp.StatusCode)
		}

		var contestResp ResponseContest
		if err := json.Unmarshal(respData, &contestResp); err != nil {
			return nil, err
		}

		if contestResp.Code != 0 {
			return nil, fmt.Errorf("nowcoder api error: code=%d, msg=%s", contestResp.Code, contestResp.Msg)
		}

		for _, item := range contestResp.Data.DataList {
			contestId, _ := item.ContestId.Int64()
			startTimeMs, _ := item.StartTime.Int64()
			endTimeMs, _ := item.EndTime.Int64()

			result = append(result, model.ContestLog{
				Platform:    spider.NowCoder,
				UserID:      userId,
				Rank:        item.Rank,
				TotalCount:  item.TotalCount,
				AcCount:     item.AcCount,
				ContestId:   strconv.FormatInt(contestId, 10),
				ContestName: item.ContestName,
				ContestUrl:  "https://ac.nowcoder.com/acm/contest/" + strconv.FormatInt(contestId, 10),
				Time:        time.Unix(startTimeMs/1000, 0),
				EndTime:     time.Unix(endTimeMs/1000, 0),
			})
		}

		// 判断是否需要继续翻页
		if !needAll || page >= contestResp.Data.PageInfo.PageCount {
			break
		}
		page++
	}

	return result, nil
}

func (nc NewNowCoder) Name() string {
	return spider.NowCoder
}
func init() {
	spider.Register(NewNowCoder{})
}
