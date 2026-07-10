package providers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	awsv2 "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/lightsail"
	"github.com/example/aws-auto-ip-recovery/backend/internal/domain"
	"github.com/example/aws-auto-ip-recovery/backend/internal/security"
)

type InstanceState struct {
	State, PublicIPv4                      string
	StaticAddress, EBSBacked, AutoPublicIP bool
}
type Eligibility struct {
	Eligible      bool   `json:"eligible"`
	State         string `json:"state,omitempty"`
	PublicIPv4    string `json:"public_ipv4,omitempty"`
	StaticAddress bool   `json:"static_address"`
	EBSBacked     bool   `json:"ebs_backed"`
	AutoPublicIP  bool   `json:"auto_public_ip"`
	Error         string `json:"error,omitempty"`
}
type DiscoveredInstance struct {
	Provider   string `json:"provider"`
	Region     string `json:"region"`
	Identifier string `json:"identifier"`
	Name       string `json:"name"`
	State      string `json:"state"`
	PublicIPv4 string `json:"public_ipv4"`
}
type ComputeProvider interface {
	Describe(context.Context, domain.Instance) (InstanceState, error)
	Eligibility(context.Context, domain.Instance) (Eligibility, error)
	Stop(context.Context, domain.Instance, bool) error
	Start(context.Context, domain.Instance) error
	Wait(context.Context, domain.Instance, string, time.Duration) (InstanceState, error)
	Discover(context.Context, string) ([]DiscoveredInstance, error)
}

type AWSFactory struct {
	DB    *sql.DB
	Vault *security.Vault
}
type awsCredentials struct{ Access, Secret, Session string }

func (f AWSFactory) creds(ctx context.Context, accountID string) (awsCredentials, error) {
	var a, s, t sql.NullString
	if e := f.DB.QueryRowContext(ctx, "SELECT access_key_id_encrypted,secret_access_key_encrypted,session_token_encrypted FROM aws_accounts WHERE id=? AND enabled=TRUE", accountID).Scan(&a, &s, &t); e != nil {
		return awsCredentials{}, e
	}
	var out awsCredentials
	var e error
	if a.Valid {
		out.Access, e = f.Vault.Decrypt(a.String, "aws:"+accountID+":access")
		if e != nil {
			return out, e
		}
	}
	if s.Valid {
		out.Secret, e = f.Vault.Decrypt(s.String, "aws:"+accountID+":secret")
		if e != nil {
			return out, e
		}
	}
	if t.Valid {
		out.Session, e = f.Vault.Decrypt(t.String, "aws:"+accountID+":session")
		if e != nil {
			return out, e
		}
	}
	if out.Access == "" || out.Secret == "" {
		return out, errors.New("AWS account credentials are incomplete")
	}
	return out, nil
}
func (f AWSFactory) config(ctx context.Context, accountID, region string) (awsv2.Config, error) {
	c, e := f.creds(ctx, accountID)
	if e != nil {
		return awsv2.Config{}, e
	}
	return config.LoadDefaultConfig(ctx, config.WithRegion(region), config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(c.Access, c.Secret, c.Session)), config.WithRetryMaxAttempts(5))
}
func (f AWSFactory) Provider(ctx context.Context, i domain.Instance) (ComputeProvider, error) {
	cfg, e := f.config(ctx, i.AWSAccountID, i.Region)
	if e != nil {
		return nil, e
	}
	switch i.Provider {
	case "lightsail":
		return &lightsailProvider{client: lightsail.NewFromConfig(cfg)}, nil
	case "ec2":
		return &ec2Provider{client: ec2.NewFromConfig(cfg)}, nil
	default:
		return nil, fmt.Errorf("unsupported provider %q", i.Provider)
	}
}

type lightsailAPI interface {
	GetInstance(context.Context, *lightsail.GetInstanceInput, ...func(*lightsail.Options)) (*lightsail.GetInstanceOutput, error)
	GetInstances(context.Context, *lightsail.GetInstancesInput, ...func(*lightsail.Options)) (*lightsail.GetInstancesOutput, error)
	StopInstance(context.Context, *lightsail.StopInstanceInput, ...func(*lightsail.Options)) (*lightsail.StopInstanceOutput, error)
	StartInstance(context.Context, *lightsail.StartInstanceInput, ...func(*lightsail.Options)) (*lightsail.StartInstanceOutput, error)
}
type lightsailProvider struct{ client lightsailAPI }

func (p *lightsailProvider) Describe(ctx context.Context, i domain.Instance) (InstanceState, error) {
	o, e := p.client.GetInstance(ctx, &lightsail.GetInstanceInput{InstanceName: awsv2.String(i.AWSIdentifier)})
	if e != nil {
		return InstanceState{}, classifyAWS(e)
	}
	if o.Instance == nil {
		return InstanceState{}, errors.New("lightsail instance not found")
	}
	state := "unknown"
	if o.Instance.State != nil {
		state = awsv2.ToString(o.Instance.State.Name)
	}
	return InstanceState{State: state, PublicIPv4: awsv2.ToString(o.Instance.PublicIpAddress), StaticAddress: awsv2.ToBool(o.Instance.IsStaticIp), EBSBacked: true, AutoPublicIP: !awsv2.ToBool(o.Instance.IsStaticIp)}, nil
}
func (p *lightsailProvider) Eligibility(ctx context.Context, i domain.Instance) (Eligibility, error) {
	s, e := p.Describe(ctx, i)
	if e != nil {
		return Eligibility{}, e
	}
	r := Eligibility{Eligible: !s.StaticAddress, State: s.State, PublicIPv4: s.PublicIPv4, StaticAddress: s.StaticAddress, EBSBacked: true, AutoPublicIP: !s.StaticAddress}
	if s.StaticAddress {
		r.Error = "Lightsail static IP is attached; stop/start cannot rotate the public IP"
	}
	return r, nil
}
func (p *lightsailProvider) Stop(ctx context.Context, i domain.Instance, force bool) error {
	_, e := p.client.StopInstance(ctx, &lightsail.StopInstanceInput{InstanceName: awsv2.String(i.AWSIdentifier), Force: awsv2.Bool(force)})
	return classifyAWS(e)
}
func (p *lightsailProvider) Start(ctx context.Context, i domain.Instance) error {
	_, e := p.client.StartInstance(ctx, &lightsail.StartInstanceInput{InstanceName: awsv2.String(i.AWSIdentifier)})
	return classifyAWS(e)
}
func (p *lightsailProvider) Wait(ctx context.Context, i domain.Instance, want string, timeout time.Duration) (InstanceState, error) {
	return waitState(ctx, p, i, want, timeout)
}
func (p *lightsailProvider) Discover(ctx context.Context, region string) ([]DiscoveredInstance, error) {
	var out []DiscoveredInstance
	var token *string
	for {
		r, e := p.client.GetInstances(ctx, &lightsail.GetInstancesInput{PageToken: token})
		if e != nil {
			return nil, classifyAWS(e)
		}
		for _, x := range r.Instances {
			state := "unknown"
			if x.State != nil {
				state = awsv2.ToString(x.State.Name)
			}
			out = append(out, DiscoveredInstance{"lightsail", region, awsv2.ToString(x.Name), awsv2.ToString(x.Name), state, awsv2.ToString(x.PublicIpAddress)})
		}
		token = r.NextPageToken
		if token == nil || *token == "" {
			break
		}
	}
	return out, nil
}

type ec2API interface {
	DescribeInstances(context.Context, *ec2.DescribeInstancesInput, ...func(*ec2.Options)) (*ec2.DescribeInstancesOutput, error)
	DescribeAddresses(context.Context, *ec2.DescribeAddressesInput, ...func(*ec2.Options)) (*ec2.DescribeAddressesOutput, error)
	StopInstances(context.Context, *ec2.StopInstancesInput, ...func(*ec2.Options)) (*ec2.StopInstancesOutput, error)
	StartInstances(context.Context, *ec2.StartInstancesInput, ...func(*ec2.Options)) (*ec2.StartInstancesOutput, error)
}
type ec2Provider struct{ client ec2API }

func (p *ec2Provider) Describe(ctx context.Context, i domain.Instance) (InstanceState, error) {
	o, e := p.client.DescribeInstances(ctx, &ec2.DescribeInstancesInput{InstanceIds: []string{i.AWSIdentifier}})
	if e != nil {
		return InstanceState{}, classifyAWS(e)
	}
	if len(o.Reservations) == 0 || len(o.Reservations[0].Instances) == 0 {
		return InstanceState{}, errors.New("ec2 instance not found")
	}
	x := o.Reservations[0].Instances[0]
	static := false
	auto := false
	for _, n := range x.NetworkInterfaces {
		if n.Association != nil {
			if n.Association.PublicIp != nil {
				auto = true
			}
		}
	}
	if x.PublicIpAddress != nil {
		addresses, lookupErr := p.client.DescribeAddresses(ctx, &ec2.DescribeAddressesInput{PublicIps: []string{awsv2.ToString(x.PublicIpAddress)}})
		if lookupErr != nil {
			return InstanceState{}, classifyAWS(lookupErr)
		}
		static = len(addresses.Addresses) > 0
		if static {
			auto = false
		}
	}
	return InstanceState{State: string(x.State.Name), PublicIPv4: awsv2.ToString(x.PublicIpAddress), StaticAddress: static, EBSBacked: x.RootDeviceType == ec2types.DeviceTypeEbs, AutoPublicIP: auto || (!static && x.PublicIpAddress != nil)}, nil
}
func (p *ec2Provider) Eligibility(ctx context.Context, i domain.Instance) (Eligibility, error) {
	s, e := p.Describe(ctx, i)
	if e != nil {
		return Eligibility{}, e
	}
	r := Eligibility{Eligible: !s.StaticAddress && s.EBSBacked && s.AutoPublicIP, State: s.State, PublicIPv4: s.PublicIPv4, StaticAddress: s.StaticAddress, EBSBacked: s.EBSBacked, AutoPublicIP: s.AutoPublicIP}
	switch {
	case s.StaticAddress:
		r.Error = "Elastic IP is associated; stop/start cannot rotate the public IP"
	case !s.EBSBacked:
		r.Error = "EC2 instance is not EBS-backed and cannot be safely stopped"
	case !s.AutoPublicIP:
		r.Error = "automatic public IPv4 assignment could not be confirmed"
	}
	return r, nil
}
func (p *ec2Provider) Stop(ctx context.Context, i domain.Instance, force bool) error {
	_, e := p.client.StopInstances(ctx, &ec2.StopInstancesInput{InstanceIds: []string{i.AWSIdentifier}, Force: &force})
	return classifyAWS(e)
}
func (p *ec2Provider) Start(ctx context.Context, i domain.Instance) error {
	_, e := p.client.StartInstances(ctx, &ec2.StartInstancesInput{InstanceIds: []string{i.AWSIdentifier}})
	return classifyAWS(e)
}
func (p *ec2Provider) Wait(ctx context.Context, i domain.Instance, want string, timeout time.Duration) (InstanceState, error) {
	return waitState(ctx, p, i, want, timeout)
}
func (p *ec2Provider) Discover(ctx context.Context, region string) ([]DiscoveredInstance, error) {
	var out []DiscoveredInstance
	var token *string
	for {
		o, e := p.client.DescribeInstances(ctx, &ec2.DescribeInstancesInput{NextToken: token})
		if e != nil {
			return nil, classifyAWS(e)
		}
		for _, r := range o.Reservations {
			for _, x := range r.Instances {
				name := awsv2.ToString(x.InstanceId)
				for _, t := range x.Tags {
					if awsv2.ToString(t.Key) == "Name" {
						name = awsv2.ToString(t.Value)
					}
				}
				out = append(out, DiscoveredInstance{"ec2", region, awsv2.ToString(x.InstanceId), name, string(x.State.Name), awsv2.ToString(x.PublicIpAddress)})
			}
		}
		token = o.NextToken
		if token == nil || *token == "" {
			break
		}
	}
	return out, nil
}

func waitState(ctx context.Context, p ComputeProvider, i domain.Instance, want string, timeout time.Duration) (InstanceState, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		s, e := p.Describe(ctx, i)
		if e == nil && strings.EqualFold(s.State, want) {
			return s, nil
		}
		select {
		case <-ctx.Done():
			return InstanceState{}, fmt.Errorf("timed out waiting for %s: %w", want, ctx.Err())
		case <-t.C:
		}
	}
}
func classifyAWS(e error) error {
	if e == nil {
		return nil
	}
	s := strings.ToLower(e.Error())
	switch {
	case strings.Contains(s, "accessdenied"), strings.Contains(s, "unauthorized"):
		return fmt.Errorf("permission_denied: %w", e)
	case strings.Contains(s, "throttl"):
		return fmt.Errorf("throttled: %w", e)
	default:
		return e
	}
}
func validatePublicIP(s string) error {
	ip, e := netip.ParseAddr(s)
	if e != nil || !ip.IsGlobalUnicast() {
		return errors.New("provider returned an invalid public IP")
	}
	return nil
}
