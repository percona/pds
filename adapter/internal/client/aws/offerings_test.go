package aws

import (
	"context"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeOfferings struct {
	offered []ec2types.InstanceType
	err     error
	asked   []*ec2.DescribeInstanceTypeOfferingsInput
}

func (f *fakeOfferings) DescribeInstanceTypeOfferings(_ context.Context, in *ec2.DescribeInstanceTypeOfferingsInput, _ ...func(*ec2.Options)) (*ec2.DescribeInstanceTypeOfferingsOutput, error) {
	f.asked = append(f.asked, in)
	if f.err != nil {
		return nil, f.err
	}
	out := &ec2.DescribeInstanceTypeOfferingsOutput{}
	for _, name := range f.offered {
		out.InstanceTypeOfferings = append(out.InstanceTypeOfferings, ec2types.InstanceTypeOffering{InstanceType: name, Location: sdkaws.String("eu-west-1")})
	}

	return out, nil
}

func offeringsInfra(o *fakeOfferings) *Infra {
	infra := newInfra(&fakeCFN{}, &fakeEKS{})
	infra.offerings = func(sdkaws.Config) offeringsAPI { return o }

	return infra
}

// The session is signed for the target's region, so the region listing is that region's.
func TestNodeTypeOfferedAsksTheRegionAboutOneType(t *testing.T) {
	fake := &fakeOfferings{offered: []ec2types.InstanceType{"m6i.large"}}

	offered, err := offeringsInfra(fake).NodeTypeOffered(context.Background(), target, "m6i.large")

	require.NoError(t, err)
	assert.True(t, offered)
	require.Len(t, fake.asked, 1)
	assert.Equal(t, ec2types.LocationTypeRegion, fake.asked[0].LocationType)
	require.Len(t, fake.asked[0].Filters, 1)
	assert.Equal(t, "instance-type", sdkaws.ToString(fake.asked[0].Filters[0].Name))
	assert.Equal(t, []string{"m6i.large"}, fake.asked[0].Filters[0].Values)
}

func TestNodeTypeOfferedSaysNoWhenTheRegionListsNothing(t *testing.T) {
	offered, err := offeringsInfra(&fakeOfferings{}).NodeTypeOffered(context.Background(), target, "r7i.xlarge")

	require.NoError(t, err)
	assert.False(t, offered)
}

func TestNodeTypeOfferedKeepsAnAWSErrorAsAnError(t *testing.T) {
	cause := apiErr("UnauthorizedOperation")

	offered, err := offeringsInfra(&fakeOfferings{err: cause}).NodeTypeOffered(context.Background(), target, "m6i.large")

	require.ErrorIs(t, err, cause)
	assert.False(t, offered, "an error is not an answer")
}

func TestNodeTypeOfferedReportsARoleThatCannotBeAssumed(t *testing.T) {
	infra := offeringsInfra(&fakeOfferings{})
	infra.assume = func(context.Context, Target) (sdkaws.Config, error) { return sdkaws.Config{}, ErrAssumeDenied }

	_, err := infra.NodeTypeOffered(context.Background(), target, "m6i.large")

	require.ErrorIs(t, err, ErrAssumeDenied)
}
