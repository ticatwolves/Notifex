variable "name" {
  description = "Repository prefix, e.g. notifex."
  type        = string
}

variable "repositories" {
  description = "Repositories under the prefix."
  type        = list(string)
  default     = ["core", "web"]
}

variable "kms_key_arn" {
  description = "CMK for image encryption."
  type        = string
}

variable "keep_images" {
  description = "Tagged images kept per repository."
  type        = number
  default     = 30
}
