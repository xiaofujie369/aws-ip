# AWS IAM permissions

Create a dedicated IAM principal for the controller. Prefer separate credentials per AWS account, rotate them regularly, and restrict use by source network or an organizational permissions boundary where possible.

## Lightsail

```json
{"Version":"2012-10-17","Statement":[{"Sid":"AWSAIRLightsail","Effect":"Allow","Action":["lightsail:GetInstance","lightsail:GetInstances","lightsail:GetStaticIps","lightsail:StopInstance","lightsail:StartInstance"],"Resource":"*"}]}
```

Lightsail read operations commonly require `Resource: "*"`. Where AWS permits resource-level restriction for start/stop, split those actions into a second statement and restrict them to the exact instance ARN. Verify the policy with the dashboard credential test and preflight.

## EC2

```json
{"Version":"2012-10-17","Statement":[{"Sid":"AWSAIRDescribe","Effect":"Allow","Action":["ec2:DescribeInstances","ec2:DescribeAddresses","ec2:DescribeNetworkInterfaces"],"Resource":"*"},{"Sid":"AWSAIRStartStopOnly","Effect":"Allow","Action":["ec2:StopInstances","ec2:StartInstances"],"Resource":["arn:aws:ec2:REGION:ACCOUNT_ID:instance/INSTANCE_ID"]}]}
```

Repeat the instance ARN or statement for each allowed region/resource. Do not add terminate, address release, volume, snapshot, network-interface detach, or security-group write actions.

EC2 rotation requires an EBS-backed instance, no Elastic IP, and automatic public IPv4 assignment after start. Lightsail rotation requires no static IP.
