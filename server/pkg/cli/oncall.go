package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jedib0t/go-pretty/v6/table"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/urfave/cli/v3"

	"github.com/fclairamb/solidping/server/pkg/cli/output"
	"github.com/fclairamb/solidping/server/pkg/client"
)

// On-call CLI shared strings, kept as constants to satisfy goconst and keep
// flag names / column headers consistent across the on-call commands.
const (
	colTimezone = "TIMEZONE"
	colRotation = "ROTATION"
	colOnCall   = "ON-CALL"
	colFrom     = "FROM"
	colTo       = "TO"
	colReason   = "REASON"
	colUser     = "USER"

	flagTimezone       = "timezone"
	flagRotationType   = "rotation-type"
	flagHandoffTime    = "handoff-time"
	flagHandoffWeekday = "handoff-weekday"
	flagUser           = "user"
	flagReason         = "reason"
	flagFrom           = "from"
	flagUntil          = "until"
	flagDays           = "days"

	flagHours            = "hours"
	flagOffHoursSchedule = "off-hours-schedule"
	flagAlways           = "always"
	offHoursNone         = "none"
	colSchedule          = "SCHEDULE"
	textNobody           = "nobody"

	msgScheduleUIDRequired = "Error: on-call schedule uid is required"
	msgOverrideArgsReq     = "Error: <schedule-uid> <override-uid> are required"
)

// oncallScheduleUIDArg reads and validates the schedule UID from the first arg.
func oncallScheduleUIDArg(cmd *cli.Command) (openapi_types.UUID, error) {
	raw := cmd.Args().First()
	if raw == "" {
		return uuid.Nil, cli.Exit(msgScheduleUIDRequired, 5)
	}

	parsed, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, cli.Exit("Error: invalid on-call schedule uid: "+err.Error(), 5)
	}

	return parsed, nil
}

// oncallHoursInput is what the hours flags ask for.
type oncallHoursInput struct {
	ranges *[]client.OncallActiveHoursRange
	next   *openapi_types.UUID
	always bool
	noNext bool
}

// oncallHoursFlags reads --hours, --off-hours-schedule and --always.
func oncallHoursFlags(cmd *cli.Command) (*oncallHoursInput, error) {
	input := &oncallHoursInput{always: cmd.Bool(flagAlways)}

	if input.always {
		if cmd.IsSet(flagHours) || cmd.IsSet(flagOffHoursSchedule) {
			return nil, cli.Exit("Error: --always does not go with --hours or --off-hours-schedule", 5)
		}

		return input, nil
	}

	if cmd.IsSet(flagHours) {
		ranges, err := parseOncallHours(cmd.StringSlice(flagHours))
		if err != nil {
			return nil, err
		}

		input.ranges = &ranges
	}

	switch value := cmd.String(flagOffHoursSchedule); {
	case !cmd.IsSet(flagOffHoursSchedule):
	case value == offHoursNone:
		input.noNext = true
	default:
		next, err := uuid.Parse(value)
		if err != nil {
			return nil, cli.Exit("Error: invalid off-hours schedule uid: "+err.Error(), 5)
		}

		input.next = &next
	}

	return input, nil
}

// oncallDayNames are the days of --hours, from 0 (Monday).
func oncallDayNames() []string {
	return []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}
}

// parseOncallHours reads ranges like "mon-fri 09:00-18:00". The flag splits its
// values on commas, so days that come without a time belong to the next value:
// "mon,wed 09:00-12:00" is one range. The server checks the times.
func parseOncallHours(values []string) ([]client.OncallActiveHoursRange, error) {
	var (
		ranges []client.OncallActiveHoursRange
		days   []int
	)

	for _, value := range values {
		fields := strings.Fields(strings.ToLower(value))
		if len(fields) == 0 || len(fields) > 2 {
			return nil, invalidOncallHours(value)
		}

		more, ok := parseOncallDays(fields[0])
		if !ok {
			return nil, invalidOncallHours(value)
		}

		days = append(days, more...)

		if len(fields) == 1 {
			continue
		}

		from, to, ok := strings.Cut(fields[1], "-")
		if !ok {
			return nil, invalidOncallHours(value)
		}

		ranges = append(ranges, client.OncallActiveHoursRange{Days: days, From: from, To: to})
		days = nil
	}

	if len(days) > 0 || len(ranges) == 0 {
		return nil, invalidOncallHours(strings.Join(values, ","))
	}

	return ranges, nil
}

func invalidOncallHours(value string) error {
	return cli.Exit(`Error: invalid --hours "`+value+`", expected "mon-fri 09:00-18:00"`, 5)
}

// parseOncallDays reads "mon" or "mon-fri". A range may go over the week-end.
func parseOncallDays(value string) ([]int, bool) {
	first, last, isRange := strings.Cut(value, "-")
	if !isRange {
		last = first
	}

	start, end := slices.Index(oncallDayNames(), first), slices.Index(oncallDayNames(), last)
	if start < 0 || end < 0 {
		return nil, false
	}

	days := []int{start}
	for day := start; day != end; {
		day = (day + 1) % 7
		days = append(days, day)
	}

	return days, true
}

// formatOncallHours writes hours as "mon,tue 09:00-18:00; sat 10:00-12:00".
func formatOncallHours(ranges []client.OncallActiveHoursRange) string {
	parts := make([]string, 0, len(ranges))

	for i := range ranges {
		days := make([]string, 0, len(ranges[i].Days))
		for _, day := range ranges[i].Days {
			days = append(days, oncallDayNames()[((day%7)+7)%7])
		}

		parts = append(parts, strings.Join(days, ",")+" "+ranges[i].From+"-"+ranges[i].To)
	}

	return strings.Join(parts, "; ")
}

// oncallNames are the names of the schedules, by UID.
type oncallNames map[openapi_types.UUID]string

// of names a schedule, by its UID when its name is not known.
func (n oncallNames) of(uid openapi_types.UUID) string {
	if name := n[uid]; name != "" {
		return name
	}

	return uid.String()
}

// now says who is on call on a schedule: "Dave", "Dave, via Nights" or
// "nobody until <time>". Empty when nobody is, whatever the hours.
func (n oncallNames) now(schedule *client.OncallSchedule) string {
	if schedule.CurrentlyOnCall == nil {
		if schedule.NextActiveAt == nil {
			return ""
		}

		return textNobody + " until " + schedule.NextActiveAt.Format(time.RFC3339)
	}

	text := schedule.CurrentlyOnCall.Name
	if via := schedule.CurrentlyOnCall.ScheduleUid; via != nil && *via != schedule.Uid {
		text += ", via " + n.of(*via)
	}

	return text
}

func namesOfSchedules(schedules []client.OncallSchedule) oncallNames {
	names := make(oncallNames, len(schedules))
	for i := range schedules {
		names[schedules[i].Uid] = schedules[i].Name
	}

	return names
}

// fetchOncallNames reads the names of the schedules. Without them the UIDs are
// shown, so a failure is not an error.
func fetchOncallNames(ctx context.Context, cliCtx *Context, apiClient *client.SolidPingClient) oncallNames {
	resp, err := apiClient.ListOncallSchedulesWithResponse(ctx, cliCtx.GetOrg())
	if err != nil || resp.JSON200 == nil || resp.JSON200.Data == nil {
		return nil
	}

	return namesOfSchedules(*resp.JSON200.Data)
}

// renderOncallSchedule prints a single schedule in text mode.
func renderOncallSchedule(schedule *client.OncallSchedule, names oncallNames) {
	output.PrintMessage(os.Stdout, "UID:          "+schedule.Uid.String())
	output.PrintMessage(os.Stdout, "Name:         "+schedule.Name)
	output.PrintMessage(os.Stdout, "Timezone:     "+schedule.Timezone)
	output.PrintMessage(os.Stdout, "Rotation:     "+schedule.RotationType)
	output.PrintMessage(os.Stdout, "Handoff time: "+schedule.HandoffTime)

	if schedule.HandoffWeekday != nil {
		output.PrintMessage(os.Stdout, "Handoff day:  "+strconv.Itoa(*schedule.HandoffWeekday))
	}

	output.PrintMessage(os.Stdout, "Start:        "+schedule.StartAt.Format(time.RFC3339))
	output.PrintMessage(os.Stdout, "iCal enabled: "+strconv.FormatBool(schedule.IcalEnabled))

	if schedule.Description != nil && *schedule.Description != "" {
		output.PrintMessage(os.Stdout, "Description:  "+*schedule.Description)
	}

	if schedule.ActiveHours != nil {
		output.PrintMessage(os.Stdout, "Hours:        "+formatOncallHours(*schedule.ActiveHours))

		next := textNobody + ", a page waits"
		if schedule.OffHoursScheduleUid != nil {
			next = names.of(*schedule.OffHoursScheduleUid)
		}

		output.PrintMessage(os.Stdout, "Other hours:  "+next)
	}

	if now := names.now(schedule); now != "" {
		output.PrintMessage(os.Stdout, "On-call now:  "+now)
	}
}

// oncallListAction lists all on-call schedules for the org.
func oncallListAction(ctx context.Context, cmd *cli.Command) error {
	cliCtx, err := NewCLIContext(cmd)
	if err != nil {
		return err
	}

	apiClient, err := cliCtx.APIHelper.GetClient(ctx)
	if err != nil {
		return cliCtx.HandleAuthError(err)
	}

	resp, err := apiClient.ListOncallSchedulesWithResponse(ctx, cliCtx.GetOrg())
	if err != nil {
		return cliCtx.HandleError("Failed to list on-call schedules", err)
	}

	if resp.StatusCode() != 200 || resp.JSON200 == nil {
		return cliCtx.HandleStatusError("Failed to list on-call schedules", resp.StatusCode())
	}

	if !cliCtx.IsText() {
		return cliCtx.Outputter.Print(resp.JSON200)
	}

	if resp.JSON200.Data == nil || len(*resp.JSON200.Data) == 0 {
		output.PrintMessage(os.Stdout, "No on-call schedules found")

		return nil
	}

	tbl := output.NewTable(os.Stdout)
	tbl.AppendHeader(table.Row{colUID, colName, colTimezone, colRotation, colOnCall})

	names := namesOfSchedules(*resp.JSON200.Data)

	for i := range *resp.JSON200.Data {
		schedule := &(*resp.JSON200.Data)[i]

		tbl.AppendRow(table.Row{
			schedule.Uid.String(),
			schedule.Name,
			schedule.Timezone,
			schedule.RotationType,
			names.now(schedule),
		})
	}

	tbl.Render()

	return nil
}

// oncallCreateAction creates a new on-call schedule.
func oncallCreateAction(ctx context.Context, cmd *cli.Command) error {
	cliCtx, err := NewCLIContext(cmd)
	if err != nil {
		return err
	}

	body, err := oncallCreateBody(cmd)
	if err != nil {
		return err
	}

	apiClient, err := cliCtx.APIHelper.GetClient(ctx)
	if err != nil {
		return cliCtx.HandleAuthError(err)
	}

	resp, err := apiClient.CreateOncallScheduleWithResponse(ctx, cliCtx.GetOrg(), *body)
	if err != nil {
		return cliCtx.HandleError("Failed to create on-call schedule", err)
	}

	if resp.StatusCode() != 201 || resp.JSON201 == nil {
		return cliCtx.HandleStatusError("Failed to create on-call schedule", resp.StatusCode())
	}

	if !cliCtx.IsText() {
		return cliCtx.Outputter.Print(resp.JSON201)
	}

	output.PrintSuccess(os.Stdout, "Created on-call schedule "+resp.JSON201.Uid.String())
	renderOncallSchedule(resp.JSON201, fetchOncallNames(ctx, cliCtx, apiClient))

	return nil
}

// oncallCreateBody reads the schedule to create from the flags.
func oncallCreateBody(cmd *cli.Command) (*client.CreateOncallScheduleJSONRequestBody, error) {
	name := cmd.String(flagName)
	if name == "" || cmd.String(flagTimezone) == "" || cmd.String(flagRotationType) == "" ||
		cmd.String(flagHandoffTime) == "" {
		return nil, cli.Exit("Error: --name, --timezone, --rotation-type and --handoff-time are required", 5)
	}

	startAt := time.Now()
	if cmd.IsSet(flagStart) {
		parsed, perr := parseTimeFlag(cmd, flagStart)
		if perr != nil {
			return nil, perr
		}

		startAt = *parsed
	}

	userUIDs, err := parseUIDSlice(cmd.StringSlice(flagUser))
	if err != nil {
		return nil, err
	}

	body := &client.CreateOncallScheduleJSONRequestBody{
		Name:           name,
		Description:    optString(cmd, flagDescription),
		Timezone:       cmd.String(flagTimezone),
		RotationType:   cmd.String(flagRotationType),
		HandoffTime:    cmd.String(flagHandoffTime),
		HandoffWeekday: optInt(cmd, flagHandoffWeekday),
		StartAt:        startAt,
	}

	if len(userUIDs) > 0 {
		body.UserUids = &userUIDs
	}

	hours, err := oncallHoursFlags(cmd)
	if err != nil {
		return nil, err
	}

	body.ActiveHours, body.OffHoursScheduleUid = hours.ranges, hours.next

	return body, nil
}

// oncallGetAction fetches a single on-call schedule by UID.
func oncallGetAction(ctx context.Context, cmd *cli.Command) error {
	cliCtx, err := NewCLIContext(cmd)
	if err != nil {
		return err
	}

	scheduleUID, err := oncallScheduleUIDArg(cmd)
	if err != nil {
		return err
	}

	apiClient, err := cliCtx.APIHelper.GetClient(ctx)
	if err != nil {
		return cliCtx.HandleAuthError(err)
	}

	resp, err := apiClient.GetOncallScheduleWithResponse(ctx, cliCtx.GetOrg(), scheduleUID)
	if err != nil {
		return cliCtx.HandleError("Failed to get on-call schedule", err)
	}

	if resp.StatusCode() != 200 || resp.JSON200 == nil {
		return cliCtx.HandleStatusError("Failed to get on-call schedule", resp.StatusCode())
	}

	if !cliCtx.IsText() {
		return cliCtx.Outputter.Print(resp.JSON200)
	}

	renderOncallSchedule(resp.JSON200, fetchOncallNames(ctx, cliCtx, apiClient))

	return nil
}

// oncallUpdateAction patches an on-call schedule.
func oncallUpdateAction(ctx context.Context, cmd *cli.Command) error {
	cliCtx, err := NewCLIContext(cmd)
	if err != nil {
		return err
	}

	scheduleUID, err := oncallScheduleUIDArg(cmd)
	if err != nil {
		return err
	}

	startAt, err := parseTimeFlag(cmd, flagStart)
	if err != nil {
		return err
	}

	body := client.UpdateOncallScheduleJSONRequestBody{
		Name:           optString(cmd, flagName),
		Description:    optString(cmd, flagDescription),
		Timezone:       optString(cmd, flagTimezone),
		RotationType:   optString(cmd, flagRotationType),
		HandoffTime:    optString(cmd, flagHandoffTime),
		HandoffWeekday: optInt(cmd, flagHandoffWeekday),
		StartAt:        startAt,
	}

	if cmd.IsSet(flagUser) {
		userUIDs, uerr := parseUIDSlice(cmd.StringSlice(flagUser))
		if uerr != nil {
			return uerr
		}

		body.UserUids = &userUIDs
	}

	hours, err := oncallHoursFlags(cmd)
	if err != nil {
		return err
	}

	body.ActiveHours, body.OffHoursScheduleUid = hours.ranges, hours.next

	payload, err := oncallUpdatePayload(&body, hours)
	if err != nil {
		return cliCtx.HandleError("Failed to update on-call schedule", err)
	}

	apiClient, err := cliCtx.APIHelper.GetClient(ctx)
	if err != nil {
		return cliCtx.HandleAuthError(err)
	}

	resp, err := apiClient.UpdateOncallScheduleWithBodyWithResponse(
		ctx, cliCtx.GetOrg(), scheduleUID, "application/json", bytes.NewReader(payload))
	if err != nil {
		return cliCtx.HandleError("Failed to update on-call schedule", err)
	}

	if resp.StatusCode() != 200 || resp.JSON200 == nil {
		return cliCtx.HandleStatusError("Failed to update on-call schedule", resp.StatusCode())
	}

	if !cliCtx.IsText() {
		return cliCtx.Outputter.Print(resp.JSON200)
	}

	output.PrintSuccess(os.Stdout, "Updated on-call schedule "+resp.JSON200.Uid.String())
	renderOncallSchedule(resp.JSON200, fetchOncallNames(ctx, cliCtx, apiClient))

	return nil
}

// oncallUpdatePayload is the PATCH body. The generated type leaves out an empty
// field, so a field to clear is added as null by hand.
func oncallUpdatePayload(body *client.UpdateOncallScheduleJSONRequestBody, hours *oncallHoursInput) ([]byte, error) {
	payload, err := json.Marshal(body)
	if err != nil || (!hours.always && !hours.noNext) {
		return payload, err
	}

	fields := map[string]any{}
	if err := json.Unmarshal(payload, &fields); err != nil {
		return nil, err
	}

	if hours.always {
		fields["activeHours"] = nil
	} else {
		fields["offHoursScheduleUid"] = nil
	}

	return json.Marshal(fields)
}

// oncallRemoveAction deletes an on-call schedule by UID.
func oncallRemoveAction(ctx context.Context, cmd *cli.Command) error {
	cliCtx, err := NewCLIContext(cmd)
	if err != nil {
		return err
	}

	scheduleUID, err := oncallScheduleUIDArg(cmd)
	if err != nil {
		return err
	}

	apiClient, err := cliCtx.APIHelper.GetClient(ctx)
	if err != nil {
		return cliCtx.HandleAuthError(err)
	}

	resp, err := apiClient.DeleteOncallScheduleWithResponse(ctx, cliCtx.GetOrg(), scheduleUID)
	if err != nil {
		return cliCtx.HandleError("Failed to remove on-call schedule", err)
	}

	if resp.StatusCode() != 204 {
		return cliCtx.HandleStatusError("Failed to remove on-call schedule", resp.StatusCode())
	}

	output.PrintSuccess(os.Stdout, "Removed on-call schedule "+scheduleUID.String())

	return nil
}

// oncallPreviewAction previews the rotation over a window.
func oncallPreviewAction(ctx context.Context, cmd *cli.Command) error {
	cliCtx, err := NewCLIContext(cmd)
	if err != nil {
		return err
	}

	scheduleUID, err := oncallScheduleUIDArg(cmd)
	if err != nil {
		return err
	}

	from, err := parseTimeFlag(cmd, flagFrom)
	if err != nil {
		return err
	}

	params := &client.PreviewOncallScheduleParams{
		From: from,
		Days: optInt(cmd, flagDays),
	}

	apiClient, err := cliCtx.APIHelper.GetClient(ctx)
	if err != nil {
		return cliCtx.HandleAuthError(err)
	}

	resp, err := apiClient.PreviewOncallScheduleWithResponse(ctx, cliCtx.GetOrg(), scheduleUID, params)
	if err != nil {
		return cliCtx.HandleError("Failed to preview on-call schedule", err)
	}

	if resp.StatusCode() != 200 || resp.JSON200 == nil {
		return cliCtx.HandleStatusError("Failed to preview on-call schedule", resp.StatusCode())
	}

	if !cliCtx.IsText() {
		return cliCtx.Outputter.Print(resp.JSON200)
	}

	if resp.JSON200.Data == nil || len(*resp.JSON200.Data) == 0 {
		output.PrintMessage(os.Stdout, "No preview slots in the requested window")

		return nil
	}

	tbl := output.NewTable(os.Stdout)
	tbl.AppendHeader(table.Row{colUser, colSchedule, colFrom, colTo})

	names := fetchOncallNames(ctx, cliCtx, apiClient)

	for i := range *resp.JSON200.Data {
		slot := &(*resp.JSON200.Data)[i]
		user, schedule := textNobody, ""

		if slot.UserUid != nil && slot.ScheduleUid != nil {
			user, schedule = slot.UserUid.String(), names.of(*slot.ScheduleUid)
		}

		tbl.AppendRow(table.Row{
			user,
			schedule,
			slot.From.Format(time.RFC3339),
			slot.To.Format(time.RFC3339),
		})
	}

	tbl.Render()

	return nil
}

// oncallOverridesListAction lists overrides on a schedule.
func oncallOverridesListAction(ctx context.Context, cmd *cli.Command) error {
	cliCtx, err := NewCLIContext(cmd)
	if err != nil {
		return err
	}

	scheduleUID, err := oncallScheduleUIDArg(cmd)
	if err != nil {
		return err
	}

	from, err := parseTimeFlag(cmd, flagFrom)
	if err != nil {
		return err
	}

	until, err := parseTimeFlag(cmd, flagUntil)
	if err != nil {
		return err
	}

	params := &client.ListOncallOverridesParams{From: from, Until: until}

	apiClient, err := cliCtx.APIHelper.GetClient(ctx)
	if err != nil {
		return cliCtx.HandleAuthError(err)
	}

	resp, err := apiClient.ListOncallOverridesWithResponse(ctx, cliCtx.GetOrg(), scheduleUID, params)
	if err != nil {
		return cliCtx.HandleError("Failed to list overrides", err)
	}

	if resp.StatusCode() != 200 || resp.JSON200 == nil {
		return cliCtx.HandleStatusError("Failed to list overrides", resp.StatusCode())
	}

	if !cliCtx.IsText() {
		return cliCtx.Outputter.Print(resp.JSON200)
	}

	if resp.JSON200.Data == nil || len(*resp.JSON200.Data) == 0 {
		output.PrintMessage(os.Stdout, "No overrides found")

		return nil
	}

	tbl := output.NewTable(os.Stdout)
	tbl.AppendHeader(table.Row{colUID, colUser, colStart, colEnd, colReason})

	for i := range *resp.JSON200.Data {
		override := &(*resp.JSON200.Data)[i]

		reason := ""
		if override.Reason != nil {
			reason = *override.Reason
		}

		tbl.AppendRow(table.Row{
			override.UID.String(),
			override.UserUID.String(),
			override.StartAt.Format(time.RFC3339),
			override.EndAt.Format(time.RFC3339),
			reason,
		})
	}

	tbl.Render()

	return nil
}

// oncallOverridesCreateAction creates an override on a schedule.
func oncallOverridesCreateAction(ctx context.Context, cmd *cli.Command) error {
	cliCtx, err := NewCLIContext(cmd)
	if err != nil {
		return err
	}

	scheduleUID, err := oncallScheduleUIDArg(cmd)
	if err != nil {
		return err
	}

	if cmd.String(flagUser) == "" || !cmd.IsSet(flagStart) || !cmd.IsSet(flagEnd) {
		return cli.Exit("Error: --user, --start and --end are required", 5)
	}

	userUID, err := uuid.Parse(cmd.String(flagUser))
	if err != nil {
		return cli.Exit("Error: invalid user uid: "+err.Error(), 5)
	}

	startAt, err := parseTimeFlag(cmd, flagStart)
	if err != nil {
		return err
	}

	endAt, err := parseTimeFlag(cmd, flagEnd)
	if err != nil {
		return err
	}

	body := client.CreateOncallOverrideJSONRequestBody{
		UserUid: userUID,
		StartAt: *startAt,
		EndAt:   *endAt,
		Reason:  optString(cmd, flagReason),
	}

	apiClient, err := cliCtx.APIHelper.GetClient(ctx)
	if err != nil {
		return cliCtx.HandleAuthError(err)
	}

	resp, err := apiClient.CreateOncallOverrideWithResponse(ctx, cliCtx.GetOrg(), scheduleUID, body)
	if err != nil {
		return cliCtx.HandleError("Failed to create override", err)
	}

	if resp.StatusCode() != 201 || resp.JSON201 == nil {
		return cliCtx.HandleStatusError("Failed to create override", resp.StatusCode())
	}

	if !cliCtx.IsText() {
		return cliCtx.Outputter.Print(resp.JSON201)
	}

	output.PrintSuccess(os.Stdout, "Created override "+resp.JSON201.UID.String())

	return nil
}

// oncallOverridesRemoveAction deletes an override.
func oncallOverridesRemoveAction(ctx context.Context, cmd *cli.Command) error {
	cliCtx, err := NewCLIContext(cmd)
	if err != nil {
		return err
	}

	if cmd.Args().Len() < 2 {
		return cli.Exit(msgOverrideArgsReq, 5)
	}

	scheduleUID, err := uuid.Parse(cmd.Args().Get(0))
	if err != nil {
		return cli.Exit("Error: invalid on-call schedule uid: "+err.Error(), 5)
	}

	overrideUID, err := uuid.Parse(cmd.Args().Get(1))
	if err != nil {
		return cli.Exit("Error: invalid override uid: "+err.Error(), 5)
	}

	apiClient, err := cliCtx.APIHelper.GetClient(ctx)
	if err != nil {
		return cliCtx.HandleAuthError(err)
	}

	resp, err := apiClient.DeleteOncallOverrideWithResponse(ctx, cliCtx.GetOrg(), scheduleUID, overrideUID)
	if err != nil {
		return cliCtx.HandleError("Failed to remove override", err)
	}

	if resp.StatusCode() != 204 {
		return cliCtx.HandleStatusError("Failed to remove override", resp.StatusCode())
	}

	output.PrintSuccess(os.Stdout, "Removed override "+overrideUID.String())

	return nil
}

// printICalFeed prints the secret + URL returned by enable/rotate.
func printICalFeed(cliCtx *Context, secret, feedURL, action string) error {
	if !cliCtx.IsText() {
		return cliCtx.Outputter.Print(map[string]string{"secret": secret, flagURL: feedURL})
	}

	output.PrintSuccess(os.Stdout, "iCal feed "+action)
	output.PrintMessage(os.Stdout, "Secret: "+secret)
	output.PrintMessage(os.Stdout, "URL:    "+feedURL)

	return nil
}

// oncallICalEnableAction enables the iCal feed for a schedule.
func oncallICalEnableAction(ctx context.Context, cmd *cli.Command) error {
	cliCtx, err := NewCLIContext(cmd)
	if err != nil {
		return err
	}

	scheduleUID, err := oncallScheduleUIDArg(cmd)
	if err != nil {
		return err
	}

	apiClient, err := cliCtx.APIHelper.GetClient(ctx)
	if err != nil {
		return cliCtx.HandleAuthError(err)
	}

	resp, err := apiClient.EnableOncallIcalFeedWithResponse(ctx, cliCtx.GetOrg(), scheduleUID)
	if err != nil {
		return cliCtx.HandleError("Failed to enable iCal feed", err)
	}

	if resp.StatusCode() != 200 || resp.JSON200 == nil {
		return cliCtx.HandleStatusError("Failed to enable iCal feed", resp.StatusCode())
	}

	return printICalFeed(cliCtx, resp.JSON200.Secret, resp.JSON200.Url, "enabled")
}

// oncallICalRotateAction rotates the iCal feed secret for a schedule.
func oncallICalRotateAction(ctx context.Context, cmd *cli.Command) error {
	cliCtx, err := NewCLIContext(cmd)
	if err != nil {
		return err
	}

	scheduleUID, err := oncallScheduleUIDArg(cmd)
	if err != nil {
		return err
	}

	apiClient, err := cliCtx.APIHelper.GetClient(ctx)
	if err != nil {
		return cliCtx.HandleAuthError(err)
	}

	resp, err := apiClient.RotateOncallIcalFeedWithResponse(ctx, cliCtx.GetOrg(), scheduleUID)
	if err != nil {
		return cliCtx.HandleError("Failed to rotate iCal feed", err)
	}

	if resp.StatusCode() != 200 || resp.JSON200 == nil {
		return cliCtx.HandleStatusError("Failed to rotate iCal feed", resp.StatusCode())
	}

	return printICalFeed(cliCtx, resp.JSON200.Secret, resp.JSON200.Url, "rotated")
}

// oncallICalDisableAction disables the iCal feed for a schedule.
func oncallICalDisableAction(ctx context.Context, cmd *cli.Command) error {
	cliCtx, err := NewCLIContext(cmd)
	if err != nil {
		return err
	}

	scheduleUID, err := oncallScheduleUIDArg(cmd)
	if err != nil {
		return err
	}

	apiClient, err := cliCtx.APIHelper.GetClient(ctx)
	if err != nil {
		return cliCtx.HandleAuthError(err)
	}

	resp, err := apiClient.DisableOncallIcalFeedWithResponse(ctx, cliCtx.GetOrg(), scheduleUID)
	if err != nil {
		return cliCtx.HandleError("Failed to disable iCal feed", err)
	}

	if resp.StatusCode() != 204 {
		return cliCtx.HandleStatusError("Failed to disable iCal feed", resp.StatusCode())
	}

	output.PrintSuccess(os.Stdout, "iCal feed disabled")

	return nil
}

// oncallICalFeedAction fetches the raw public iCal feed by its secret.
func oncallICalFeedAction(ctx context.Context, cmd *cli.Command) error {
	cliCtx, err := NewCLIContext(cmd)
	if err != nil {
		return err
	}

	secret := cmd.Args().First()
	if secret == "" {
		return cli.Exit("Error: feed secret is required", 5)
	}

	apiClient, err := cliCtx.APIHelper.GetClient(ctx)
	if err != nil {
		return cliCtx.HandleAuthError(err)
	}

	feed, err := apiClient.GetOnCallICalFeed(ctx, secret)
	if err != nil {
		return cliCtx.HandleError("Failed to fetch iCal feed", err)
	}

	output.PrintMessage(os.Stdout, feed)

	return nil
}
