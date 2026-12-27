mock_provider "aws" {}
variables {
  account_id     = "123456789012"
  google_subject = "100000000000000000001"
}
run "trust" {
  command = plan
  assert {
    condition     = length(aws_iam_role_policy.inventory) == 0
    error_message = "EC2 inventory requires explicit regions."
  }
  assert {
    condition = jsondecode(aws_iam_role.billing.assume_role_policy).Statement[0].Condition.StringEquals == {
      "accounts.google.com:sub"  = var.google_subject
      "accounts.google.com:aud"  = var.google_subject
      "accounts.google.com:oaud" = "arn:aws:iam::123456789012:role/FinOpsBillingReader"
    }
    error_message = "The Google token subject, authorized party and audience must all match."
  }
}
run "inventory" {
  command = plan
  variables { inventory_regions = ["us-east-1"] }
  assert {
    condition     = jsondecode(aws_iam_role_policy.inventory[0].policy).Statement[0].Action == ["ec2:DescribeInstances", "ec2:DescribeVolumes"] && jsondecode(aws_iam_role_policy.inventory[0].policy).Statement[0].Condition.StringEquals["aws:RequestedRegion"] == ["us-east-1"]
    error_message = "Limit EC2 reads to the requested regions."
  }
}
