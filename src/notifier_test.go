package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/costexplorer"
	"github.com/aws/aws-sdk-go-v2/service/costexplorer/types"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	ssmtypes "github.com/aws/aws-sdk-go-v2/service/ssm/types"
)

type fakeCostExplorer struct{ t *testing.T }

func (f fakeCostExplorer) GetCostAndUsage(_ context.Context, in *costexplorer.GetCostAndUsageInput, _ ...func(*costexplorer.Options)) (*costexplorer.GetCostAndUsageOutput, error) {
	if start, end := aws.ToString(in.TimePeriod.Start), aws.ToString(in.TimePeriod.End); start != "2024-05-01" || end != "2024-05-20" {
		f.t.Errorf("period = %s to %s", start, end)
	}
	cost := func(amount string) map[string]types.MetricValue {
		return map[string]types.MetricValue{"AmortizedCost": {Amount: aws.String(amount)}}
	}
	result := types.ResultByTime{Total: cost("15.8049")}
	if len(in.GroupBy) > 0 {
		result = types.ResultByTime{Groups: []types.Group{
			{Keys: []string{"AWS Lambda"}, Metrics: cost("0.0000012")},
			{Keys: []string{"Amazon S3"}, Metrics: cost("3.5")},
			{Keys: []string{"Tax"}, Metrics: cost("12.3049")},
			{Keys: []string{"Refund"}, Metrics: cost("-0.0001")},
		}}
	}
	return &costexplorer.GetCostAndUsageOutput{ResultsByTime: []types.ResultByTime{result}}, nil
}

type fakeSSM struct {
	t   *testing.T
	url string
}

func (f fakeSSM) GetParameter(_ context.Context, in *ssm.GetParameterInput, _ ...func(*ssm.Options)) (*ssm.GetParameterOutput, error) {
	if aws.ToString(in.Name) != "/Slack/test/Billing/WebhookUrl" || !aws.ToBool(in.WithDecryption) {
		f.t.Errorf("unexpected GetParameter input: %+v", in)
	}
	return &ssm.GetParameterOutput{Parameter: &ssmtypes.Parameter{Value: aws.String(f.url)}}, nil
}

func newTestNotifier(t *testing.T, url string) *notifier {
	return &notifier{
		ce:               fakeCostExplorer{t},
		ssm:              fakeSSM{t, url},
		http:             http.DefaultClient,
		webhookParamName: "/Slack/test/Billing/WebhookUrl",
		now:              func() time.Time { return time.Date(2024, 5, 20, 0, 0, 0, 0, time.UTC) },
	}
}

func TestRunPostsToSlack(t *testing.T) {
	var got slackMessage
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s", r.Method)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
		}
		io.WriteString(w, "ok")
	}))
	defer server.Close()

	if err := newTestNotifier(t, server.URL).run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(got.Attachments) != 1 {
		t.Fatalf("attachments = %+v", got.Attachments)
	}
	want := slackAttachment{
		Color:   "good",
		Pretext: "05/01～05/19の請求額は、15.8 USDです。",
		Text:    "- Amazon S3: 3.5 USD\n- Tax: 12.3 USD",
	}
	if got.Attachments[0] != want {
		t.Errorf("attachment = %+v, want %+v", got.Attachments[0], want)
	}
}

func TestRunFailsOnSlackError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "no_service", http.StatusNotFound)
	}))
	defer server.Close()

	err := newTestNotifier(t, server.URL).run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "no_service") {
		t.Errorf("err = %v, want it to contain the Slack response", err)
	}
}

func TestRunDoesNotLeakWebhookURL(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close() // refuse connections

	for _, url := range []string{server.URL + "/secret", "http://bad host/secret"} {
		err := newTestNotifier(t, url).run(context.Background())
		if err == nil {
			t.Errorf("%s: want an error", url)
		} else if strings.Contains(err.Error(), "secret") {
			t.Errorf("error leaks the webhook URL: %v", err)
		}
	}
}
