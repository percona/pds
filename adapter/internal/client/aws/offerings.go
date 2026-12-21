package aws

import (
	"context"
	"fmt"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
)

type offeringsAPI interface {
	DescribeInstanceTypeOfferings(context.Context, *ec2.DescribeInstanceTypeOfferingsInput, ...func(*ec2.Options)) (*ec2.DescribeInstanceTypeOfferingsOutput, error)
}

// NodeTypeOffered asks the target's region whether it offers the instance type.
// It needs ec2:DescribeInstanceTypeOfferings, which the control plane's role
// already holds through ec2:Describe*. An error is not an answer: the caller
// decides what a type it could not ask about means.
func (i *Infra) NodeTypeOffered(ctx context.Context, t Target, instanceType string) (bool, error) {
	session, err := i.assume(ctx, t)
	if err != nil {
		return false, err
	}
	out, err := i.offerings(session).DescribeInstanceTypeOfferings(ctx, &ec2.DescribeInstanceTypeOfferingsInput{
		LocationType: ec2types.LocationTypeRegion,
		Filters:      []ec2types.Filter{{Name: sdkaws.String("instance-type"), Values: []string{instanceType}}},
	})
	if err != nil {
		return false, fmt.Errorf("describe instance type offerings: %w", err)
	}

	return len(out.InstanceTypeOfferings) > 0, nil
}
