# Read back the last run of action.ansible_playbook_run.site. Use the same
# run_id expression as the action (here a random_id kept in state; see the
# action example). Data sources read at plan time, before actions run, so this
# shows the run from the previous apply; before the first run, found is false.
data "ansible_run" "site" {
  run_id = "${var.env}-site-${random_id.site_run.hex}"

  # Optional jq over the run's job events; query_result is sensitive.
  query = "[.[] | select(.event == \"runner_on_failed\") | .event_data.task] | unique"
}

output "site_status" {
  value = data.ansible_run.site.found ? data.ansible_run.site.status : "not run yet"
}

output "site_changed_hosts" {
  value = data.ansible_run.site.changed_hosts
}
