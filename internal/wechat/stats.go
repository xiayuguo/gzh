package wechat

import (
	"context"
	"fmt"
	"time"
)

var statsEndpoints = map[string]string{
	"user-summary":    "/datacube/getusersummary",
	"user-cumulate":   "/datacube/getusercumulate",
	"article-summary": "/datacube/getarticlesummary",
	"article-total":   "/datacube/getarticletotal",
	"user-read":       "/datacube/getuserread",
	"user-share":      "/datacube/getusershare",
}

// Stats queries one of WeChat's datacube analytics endpoints.
// beginDate and endDate must use YYYY-MM-DD format.
func (c *Client) Stats(ctx context.Context, metric, beginDate, endDate string) (map[string]any, error) {
	apiPath, ok := statsEndpoints[metric]
	if !ok {
		return nil, newErr("INVALID_METRIC", "支持的统计指标：user-summary, user-cumulate, article-summary, article-total, user-read, user-share。", boolPtr(true))
	}
	if _, err := time.Parse("2006-01-02", beginDate); err != nil {
		return nil, newErr("INVALID_DATE", fmt.Sprintf("begin 日期格式须为 YYYY-MM-DD：%s", beginDate), boolPtr(true))
	}
	if _, err := time.Parse("2006-01-02", endDate); err != nil {
		return nil, newErr("INVALID_DATE", fmt.Sprintf("end 日期格式须为 YYYY-MM-DD：%s", endDate), boolPtr(true))
	}
	return c.callJSON(ctx, apiPath, map[string]any{
		"begin_date": beginDate,
		"end_date":   endDate,
	}, nil)
}
