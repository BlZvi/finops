variable "inventory_regions" {
  type        = set(string)
  default     = []
  description = "Optional EC2 inventory regions. Empty means billing access alone."
  validation {
    condition     = alltrue([for region in var.inventory_regions : can(regex("^[a-z]{2}(-[a-z]+)+-[0-9]+$", region))])
    error_message = "Use explicit region names."
  }
}
resource "aws_iam_role_policy" "inventory" {
  count = length(var.inventory_regions) > 0 ? 1 : 0
  name  = "inventory-read"
  role  = aws_iam_role.billing.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Action    = ["ec2:DescribeInstances", "ec2:DescribeVolumes"]
      Resource  = "*"
      Condition = { StringEquals = { "aws:RequestedRegion" = sort(tolist(var.inventory_regions)) } }
    }]
  })
}
