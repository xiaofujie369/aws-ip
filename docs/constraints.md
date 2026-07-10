# Technical constraints

- Public IP rotation is impossible for Lightsail instances with a static IP and EC2 instances with an Elastic IP; monitoring remains available but automation is blocked.
- EC2 rotation additionally depends on an EBS-backed root device and automatic public IPv4 assignment on start.
- AWS and Cloudflare eventual consistency means state, address, and DNS waits are bounded polling loops.
- Cloudflare-proxied records do not expose the origin address in public DNS, so API content verification is authoritative for those records.
- Controller-only probes do not establish reachability from another geography. Deploy at least two remote agents for meaningful regional quorum.
- ICMP is best effort and never counts as the sole health signal.
