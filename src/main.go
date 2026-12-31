package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/aws/aws-lambda-go/lambda"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/costexplorer"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
)

func main() {
	cfg, err := config.LoadDefaultConfig(context.Background())
	if err != nil {
		log.Fatalf("load AWS config: %v", err)
	}
	n := &notifier{
		ce:               costexplorer.NewFromConfig(cfg),
		ssm:              ssm.NewFromConfig(cfg),
		http:             http.DefaultClient,
		webhookParamName: os.Getenv("WEBHOOKURL_PARAM_NAME"),
		now:              time.Now,
	}
	lambda.Start(n.run)
}
