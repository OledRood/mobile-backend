package s3

import (
	"context"
	"fmt"
	"io"
	"mobile-backend/internal/config"
	"mobile-backend/internal/observability"
	"mobile-backend/internal/storage"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
)

type Storage struct {
	Client *awss3.Client
	Bucket string
}

func NewStorage(ctx context.Context, cfg *config.S3) (*Storage, error) {
	provider := credentials.NewStaticCredentialsProvider(
		cfg.AccessKeyID,
		cfg.SecretAccessKey,
		"",
	)
	sdkConfig, err := awsconfig.LoadDefaultConfig(
		ctx,
		awsconfig.WithRegion(cfg.Region),
		awsconfig.WithCredentialsProvider(provider),
	)

	if err != nil {
		return nil, err
	}

	client := awss3.NewFromConfig(sdkConfig, func(opts *awss3.Options) {
		opts.BaseEndpoint = aws.String(cfg.Endpoint)
		opts.UsePathStyle = true
	})

	return &Storage{
		Client: client,
		Bucket: cfg.Bucket,
	}, nil
}

func (s *Storage) Check(ctx context.Context) error {
	_, err := s.Client.HeadBucket(ctx, &awss3.HeadBucketInput{
		Bucket: aws.String(s.Bucket),
	})
	if err != nil {
		return convertS3Error(err)
	}
	return nil
}

func (s *Storage) Head(ctx context.Context, key string) (err error) {
	ctx, span := observability.Tracer.Start(ctx, "s3.head", trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.String("rpc.system", "aws-api"), attribute.String("rpc.service", "S3")))
	defer func() { observability.End(span, err) }()
	_, err = s.Client.HeadObject(ctx, &awss3.HeadObjectInput{
		Bucket: &s.Bucket,
		Key:    &key,
	})
	if err != nil {
		return convertS3Error(err)
	}
	return nil
}

func (s *Storage) Put(ctx context.Context, key, contentType string, body io.ReadSeeker, size int64) error {
	return s.put(ctx, key, contentType, body, size, nil)
}

func (s *Storage) PutIfAbsent(ctx context.Context, key, contentType string, body io.ReadSeeker, size int64) error {
	return s.put(ctx, key, contentType, body, size, aws.String("*"))
}

func (s *Storage) put(ctx context.Context, key, contentType string, body io.ReadSeeker, size int64, ifNoneMatch *string) (err error) {
	ctx, span := observability.Tracer.Start(ctx, "s3.put", trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.String("rpc.system", "aws-api"), attribute.String("rpc.service", "S3")))
	defer func() { observability.End(span, err) }()
	_, err = s.Client.PutObject(ctx, &awss3.PutObjectInput{
		Bucket:        &s.Bucket,
		Key:           &key,
		Body:          body,
		ContentLength: aws.Int64(size),
		IfNoneMatch:   ifNoneMatch,
		ContentType:   &contentType})

	if err != nil {
		return convertS3Error(err)
	}
	return nil
}

func (s *Storage) Get(ctx context.Context, key string) (_ io.ReadCloser, err error) {
	ctx, span := observability.Tracer.Start(ctx, "s3.get", trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.String("rpc.system", "aws-api"), attribute.String("rpc.service", "S3")))
	defer func() { observability.End(span, err) }()
	params := &awss3.GetObjectInput{
		Bucket: &s.Bucket,
		Key:    &key,
	}
	objectOutput, err := s.Client.GetObject(ctx, params)

	if err != nil {
		return nil, convertS3Error(err)
	}

	return objectOutput.Body, nil

}

func (s *Storage) Delete(ctx context.Context, key string) error {

	params := &awss3.DeleteObjectInput{
		Bucket: &s.Bucket,
		Key:    &key,
	}
	_, err := s.Client.DeleteObject(ctx, params)

	if err != nil {
		return convertS3Error(err)
	}

	return nil

}

func (s *Storage) ListPage(ctx context.Context, token *string, prefix string) ([]storage.ObjectInfo, *string, error) {
	input := awss3.ListObjectsV2Input{
		Bucket:            &s.Bucket,
		Prefix:            aws.String(prefix),
		ContinuationToken: token,
	}

	output, err := s.Client.ListObjectsV2(ctx, &input)

	if err != nil {
		return nil, nil, convertS3Error(err)
	}

	var objects []storage.ObjectInfo

	for _, obj := range output.Contents {
		if obj.Key == nil || obj.LastModified == nil || *obj.Key == "" {
			continue
		}

		objects = append(objects, storage.ObjectInfo{
			Key:          *obj.Key,
			LastModified: *obj.LastModified,
		})
	}
	if !aws.ToBool(output.IsTruncated) {
		return objects, nil, nil
	}

	nextToken := output.NextContinuationToken

	if nextToken == nil || aws.ToString(nextToken) == "" || aws.ToString(nextToken) == aws.ToString(token) {
		return nil, nil, fmt.Errorf("%w: invalid next token", storage.ErrStorage)
	}

	return objects, nextToken, nil
}
