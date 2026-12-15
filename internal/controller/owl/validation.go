package owl

import (
	"github.com/welovemedia/ffmate/v2/internal/dto"
	"goyave.dev/goyave/v5"
	v "goyave.dev/goyave/v5/validation"
)

func (c *Controller) SeriesRequest(_ *goyave.Request) v.RuleSet {
	return v.RuleSet{
		{Path: "name", Rules: v.List{v.String()}},
		{Path: "instance", Rules: v.List{v.String()}},
	}
}

func (c *Controller) QueryRequest(_ *goyave.Request) v.RuleSet {
	return v.RuleSet{
		{Path: "name", Rules: v.List{v.Required(), v.String()}},
		{Path: "fn", Rules: v.List{v.String(), v.In([]string{
			string(dto.MetricFnAvg), string(dto.MetricFnMin), string(dto.MetricFnMax), string(dto.MetricFnLast),
			string(dto.MetricFnIncrease), string(dto.MetricFnRate),
			string(dto.MetricFnP50), string(dto.MetricFnP90), string(dto.MetricFnP95), string(dto.MetricFnP99),
		})}},
		{Path: "agg", Rules: v.List{v.String(), v.In([]string{
			string(dto.MetricAggSum), string(dto.MetricAggAvg), string(dto.MetricAggMin), string(dto.MetricAggMax),
		})}},
		{Path: "by", Rules: v.List{v.String()}},
		{Path: "match", Rules: v.List{v.String()}},
		{Path: "instance", Rules: v.List{v.String()}},
		{Path: "from", Rules: v.List{v.Int64(), v.Min(0)}},
		{Path: "to", Rules: v.List{v.Int64(), v.Min(0)}},
		{Path: "step", Rules: v.List{v.Int64(), v.Between(1, 86400)}},
		{Path: "limit", Rules: v.List{v.Int(), v.Between(1, 100)}},
	}
}

func (c *Controller) DeleteRequest(_ *goyave.Request) v.RuleSet {
	return v.RuleSet{
		{Path: "name", Rules: v.List{v.String()}},
		{Path: "instance", Rules: v.List{v.String()}},
		{Path: "before", Rules: v.List{v.Int64(), v.Min(0)}},
	}
}
