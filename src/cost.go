package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/costexplorer"
	"github.com/aws/aws-sdk-go-v2/service/costexplorer/types"
)

const costMetric = "AmortizedCost"

type costExplorerAPI interface {
	GetCostAndUsage(context.Context, *costexplorer.GetCostAndUsageInput, ...func(*costexplorer.Options)) (*costexplorer.GetCostAndUsageOutput, error)
}

type serviceCost struct {
	name   string
	amount float64
}

// billingPeriod returns the month to date as [start, end). On the first of the
// month that range is empty, so it returns the whole previous month instead.
func billingPeriod(now time.Time) (start, end time.Time) {
	end = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	start = end.AddDate(0, 0, 1-end.Day())
	if start.Equal(end) {
		start = start.AddDate(0, -1, 0)
	}
	return start, end
}

func (n *notifier) totalCost(ctx context.Context, start, end time.Time) (float64, error) {
	result, err := n.monthlyCost(ctx, start, end, nil)
	if err != nil {
		return 0, fmt.Errorf("get total cost: %w", err)
	}
	amount, err := parseAmount(result.Total)
	if err != nil {
		return 0, fmt.Errorf("get total cost: %w", err)
	}
	return amount, nil
}

func (n *notifier) serviceCosts(ctx context.Context, start, end time.Time) ([]serviceCost, error) {
	result, err := n.monthlyCost(ctx, start, end, []types.GroupDefinition{
		{Type: types.GroupDefinitionTypeDimension, Key: aws.String("SERVICE")},
	})
	if err != nil {
		return nil, fmt.Errorf("get cost by service: %w", err)
	}
	costs := make([]serviceCost, 0, len(result.Groups))
	for _, group := range result.Groups {
		name := strings.Join(group.Keys, ", ")
		amount, err := parseAmount(group.Metrics)
		if err != nil {
			return nil, fmt.Errorf("get cost of %q: %w", name, err)
		}
		costs = append(costs, serviceCost{name: name, amount: amount})
	}
	return costs, nil
}

func (n *notifier) monthlyCost(ctx context.Context, start, end time.Time, groupBy []types.GroupDefinition) (types.ResultByTime, error) {
	out, err := n.ce.GetCostAndUsage(ctx, &costexplorer.GetCostAndUsageInput{
		TimePeriod: &types.DateInterval{
			Start: aws.String(start.Format(time.DateOnly)),
			End:   aws.String(end.Format(time.DateOnly)),
		},
		Granularity: types.GranularityMonthly,
		Metrics:     []string{costMetric},
		GroupBy:     groupBy,
	})
	if err != nil {
		return types.ResultByTime{}, err
	}
	if len(out.ResultsByTime) == 0 {
		return types.ResultByTime{}, errors.New("Cost Explorer returned no results")
	}
	return out.ResultsByTime[0], nil
}

func parseAmount(metrics map[string]types.MetricValue) (float64, error) {
	metric, ok := metrics[costMetric]
	if !ok {
		return 0, fmt.Errorf("metric %s is missing", costMetric)
	}
	return strconv.ParseFloat(aws.ToString(metric.Amount), 64)
}
