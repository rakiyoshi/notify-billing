package main

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
)

type ssmAPI interface {
	GetParameter(context.Context, *ssm.GetParameterInput, ...func(*ssm.Options)) (*ssm.GetParameterOutput, error)
}

type notifier struct {
	ce               costExplorerAPI
	ssm              ssmAPI
	http             *http.Client
	webhookParamName string
	now              func() time.Time
}

func (n *notifier) run(ctx context.Context) error {
	start, end := billingPeriod(n.now().UTC())

	total, err := n.totalCost(ctx, start, end)
	if err != nil {
		return err
	}
	services, err := n.serviceCosts(ctx, start, end)
	if err != nil {
		return err
	}
	webhookURL, err := n.webhookURL(ctx)
	if err != nil {
		return err
	}
	return n.postSlack(ctx, webhookURL, buildMessage(start, end, total, services))
}

func (n *notifier) webhookURL(ctx context.Context) (string, error) {
	out, err := n.ssm.GetParameter(ctx, &ssm.GetParameterInput{
		Name:           aws.String(n.webhookParamName),
		WithDecryption: aws.Bool(true),
	})
	if err != nil {
		return "", fmt.Errorf("get webhook URL from SSM: %w", err)
	}
	return aws.ToString(out.Parameter.Value), nil
}
