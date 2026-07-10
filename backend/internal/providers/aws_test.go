package providers

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/lightsail"
	lighttypes "github.com/aws/aws-sdk-go-v2/service/lightsail/types"
	"github.com/example/aws-auto-ip-recovery/backend/internal/domain"
)

type fakeLightsail struct {
	static        bool
	state         string
	ip            string
	stops, starts int
}

func (f *fakeLightsail) GetInstance(context.Context, *lightsail.GetInstanceInput, ...func(*lightsail.Options)) (*lightsail.GetInstanceOutput, error) {
	return &lightsail.GetInstanceOutput{Instance: &lighttypes.Instance{Name: aws.String("test"), State: &lighttypes.InstanceState{Name: aws.String(f.state)}, PublicIpAddress: aws.String(f.ip), IsStaticIp: aws.Bool(f.static)}}, nil
}
func (f *fakeLightsail) GetInstances(context.Context, *lightsail.GetInstancesInput, ...func(*lightsail.Options)) (*lightsail.GetInstancesOutput, error) {
	return &lightsail.GetInstancesOutput{Instances: []lighttypes.Instance{{Name: aws.String("test"), State: &lighttypes.InstanceState{Name: aws.String(f.state)}, PublicIpAddress: aws.String(f.ip)}}}, nil
}
func (f *fakeLightsail) StopInstance(context.Context, *lightsail.StopInstanceInput, ...func(*lightsail.Options)) (*lightsail.StopInstanceOutput, error) {
	f.stops++
	return &lightsail.StopInstanceOutput{}, nil
}
func (f *fakeLightsail) StartInstance(context.Context, *lightsail.StartInstanceInput, ...func(*lightsail.Options)) (*lightsail.StartInstanceOutput, error) {
	f.starts++
	return &lightsail.StartInstanceOutput{}, nil
}

func TestLightsailStaticIPRejected(t *testing.T) {
	fake := &fakeLightsail{static: true, state: "running", ip: "1.1.1.1"}
	p := &lightsailProvider{client: fake}
	elig, err := p.Eligibility(context.Background(), domain.Instance{AWSIdentifier: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if elig.Eligible || elig.Error == "" {
		t.Fatalf("static IP must be rejected: %+v", elig)
	}
}
func TestLightsailSafeOperations(t *testing.T) {
	fake := &fakeLightsail{state: "running", ip: "1.1.1.1"}
	p := &lightsailProvider{client: fake}
	if e := p.Stop(context.Background(), domain.Instance{AWSIdentifier: "test"}, false); e != nil {
		t.Fatal(e)
	}
	if e := p.Start(context.Background(), domain.Instance{AWSIdentifier: "test"}); e != nil {
		t.Fatal(e)
	}
	if fake.stops != 1 || fake.starts != 1 {
		t.Fatal("start/stop operations were not called exactly once")
	}
}
