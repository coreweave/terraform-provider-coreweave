package iam

import (
	"context"
	"fmt"
	"time"

	directoryv1alpha "buf.build/gen/go/coreweave/directory/protocolbuffers/go/coreweave/directory/v1alpha"
	"github.com/coreweave/terraform-provider-coreweave/coreweave"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

var (
	_ resource.Resource                = &ServiceAccountResource{}
	_ resource.ResourceWithConfigure   = &ServiceAccountResource{}
	_ resource.ResourceWithImportState = &ServiceAccountResource{}
)

type ServiceAccountResource struct {
	client         *coreweave.Client
	readBackPolicy createReadBackPolicy
}

type ServiceAccountResourceModel struct {
	ID             types.String `tfsdk:"id"`
	OrganizationID types.String `tfsdk:"organization_id"`
	Name           types.String `tfsdk:"name"`
	UID            types.String `tfsdk:"uid"`
	Creator        types.String `tfsdk:"creator"`
	DisplayName    types.String `tfsdk:"display_name"`
	SystemManaged  types.Bool   `tfsdk:"system_managed"`
	Active         types.Bool   `tfsdk:"active"`
	CreatedAt      types.String `tfsdk:"created_at"`
	UpdatedAt      types.String `tfsdk:"updated_at"`
}

func NewServiceAccountResource() resource.Resource {
	return newServiceAccountResource(defaultCreateReadBackPolicy())
}

func newServiceAccountResource(policy createReadBackPolicy) resource.Resource {
	return &ServiceAccountResource{readBackPolicy: policy}
}

func (r *ServiceAccountResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_iam_service_account"
}

func (r *ServiceAccountResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	immutable := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	computed := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: iamPrivateBetaBanner + "\n\nCreates and manages a CoreWeave service account.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Required: true, PlanModifiers: immutable,
				MarkdownDescription: "The caller-chosen service account ID used as the final segment of the resource name.",
				Validators:          []validator.String{stringvalidator.RegexMatches(resourceIDPattern, "must start with a lowercase letter, contain only lowercase letters, digits, or hyphens, end with a letter or digit, and be at most 63 characters")},
			},
			"organization_id": schema.StringAttribute{
				Required: true, PlanModifiers: immutable,
				MarkdownDescription: "The six-character ID of the CoreWeave organization that owns the service account.",
				Validators:          []validator.String{stringvalidator.RegexMatches(organizationIDPattern, "must contain exactly six lowercase letters or digits")},
			},
			"name":    schema.StringAttribute{Computed: true, MarkdownDescription: "The canonical resource name.", PlanModifiers: computed},
			"uid":     schema.StringAttribute{Computed: true, MarkdownDescription: "The server-generated unique identifier.", PlanModifiers: computed},
			"creator": schema.StringAttribute{Computed: true, MarkdownDescription: "The canonical resource name of the user that created the service account.", PlanModifiers: computed},
			"display_name": schema.StringAttribute{
				Optional: true, MarkdownDescription: "An optional human-readable display name.",
				Validators: []validator.String{stringvalidator.UTF8LengthAtMost(63)},
			},
			"system_managed": schema.BoolAttribute{
				Computed:            true,
				MarkdownDescription: "Whether CoreWeave or an organization administrator manages this service account.",
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"active": schema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Whether the service account may authenticate. When omitted, Terraform observes but does not manage activation state. Because the create API does not accept activation state, an account created with `active = false` is briefly active before Terraform deactivates it.",
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"created_at": schema.StringAttribute{Computed: true, MarkdownDescription: "The RFC 3339 creation timestamp.", PlanModifiers: computed},
			"updated_at": schema.StringAttribute{Computed: true, MarkdownDescription: "The RFC 3339 last-update timestamp."},
		},
	}
}

func (r *ServiceAccountResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, ok := req.ProviderData.(*coreweave.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected Resource Configure Type", fmt.Sprintf("Expected *coreweave.Client, got %T.", req.ProviderData))
		return
	}
	r.client = client
}

func (m *ServiceAccountResourceModel) setFromProto(account *directoryv1alpha.ServiceAccount) error {
	if account == nil {
		return fmt.Errorf("service account is missing")
	}
	if account.GetName() == "" {
		return fmt.Errorf("service account name is missing")
	}
	organizationID, id, err := parseServiceAccountName(account.GetName())
	if err != nil {
		return err
	}
	if account.GetUid() == "" {
		return fmt.Errorf("service account UID is missing")
	}
	m.ID = types.StringValue(id)
	m.OrganizationID = types.StringValue(organizationID)
	m.Name = types.StringValue(account.GetName())
	m.UID = types.StringValue(account.GetUid())
	if account.HasCreator() {
		m.Creator = types.StringValue(account.GetCreator())
	} else {
		m.Creator = types.StringNull()
	}
	if account.HasDisplayName() {
		m.DisplayName = types.StringValue(account.GetDisplayName())
	} else {
		m.DisplayName = types.StringNull()
	}
	m.SystemManaged = types.BoolValue(account.GetSystemManaged())
	m.Active = activeValue(account)
	m.CreatedAt = timestampValue(account.GetCreateTime())
	m.UpdatedAt = timestampValue(account.GetUpdateTime())
	return nil
}

// activeValue keeps an activation state that the API did not report distinct
// from false, so an unset field is never mistaken for an inactive account.
func activeValue(account *directoryv1alpha.ServiceAccount) types.Bool {
	if !account.HasActive() {
		return types.BoolNull()
	}
	return types.BoolValue(account.GetActive())
}

// fillUnknownFromProto resolves only attributes that remain unknown in the
// plan. It is used when an update request resolves to a no-op so that remote
// drift cannot overwrite values Terraform already planned to preserve.
func (m *ServiceAccountResourceModel) fillUnknownFromProto(account *directoryv1alpha.ServiceAccount) error {
	if account == nil {
		return fmt.Errorf("service account is missing")
	}
	if account.GetName() == "" {
		return fmt.Errorf("service account name is missing")
	}
	organizationID, id, err := parseServiceAccountName(account.GetName())
	if err != nil {
		return err
	}
	if account.GetUid() == "" {
		return fmt.Errorf("service account UID is missing")
	}
	if m.ID.IsUnknown() {
		m.ID = types.StringValue(id)
	}
	if m.OrganizationID.IsUnknown() {
		m.OrganizationID = types.StringValue(organizationID)
	}
	if m.Name.IsUnknown() {
		m.Name = types.StringValue(account.GetName())
	}
	if m.UID.IsUnknown() {
		m.UID = types.StringValue(account.GetUid())
	}
	if m.Creator.IsUnknown() {
		if account.HasCreator() {
			m.Creator = types.StringValue(account.GetCreator())
		} else {
			m.Creator = types.StringNull()
		}
	}
	if m.DisplayName.IsUnknown() {
		if account.HasDisplayName() {
			m.DisplayName = types.StringValue(account.GetDisplayName())
		} else {
			m.DisplayName = types.StringNull()
		}
	}
	if m.SystemManaged.IsUnknown() {
		m.SystemManaged = types.BoolValue(account.GetSystemManaged())
	}
	if m.Active.IsUnknown() {
		m.Active = activeValue(account)
	}
	if m.CreatedAt.IsUnknown() {
		m.CreatedAt = timestampValue(account.GetCreateTime())
	}
	if m.UpdatedAt.IsUnknown() {
		m.UpdatedAt = timestampValue(account.GetUpdateTime())
	}
	return nil
}

func (m *ServiceAccountResourceModel) createRequest() *directoryv1alpha.CreateServiceAccountRequest {
	account := &directoryv1alpha.ServiceAccount{}
	if !m.DisplayName.IsNull() && !m.DisplayName.IsUnknown() {
		account.SetDisplayName(m.DisplayName.ValueString())
	}
	request := &directoryv1alpha.CreateServiceAccountRequest{ServiceAccount: account}
	request.SetParent("organizations/" + m.OrganizationID.ValueString())
	request.SetServiceAccountId(m.ID.ValueString())
	return request
}

type serviceAccountReady func(*directoryv1alpha.ServiceAccount) bool

// readBackServiceAccount retries NotFound and visible responses that have not
// reached the requested state. The shared client owns transport retries, so
// other error codes are returned immediately.
func readBackServiceAccount(
	ctx context.Context,
	policy createReadBackPolicy,
	get func(context.Context) (*directoryv1alpha.ServiceAccount, error),
	ready serviceAccountReady,
) (*directoryv1alpha.ServiceAccount, error) {
	retryCtx, cancel := context.WithTimeout(ctx, policy.timeout)
	defer cancel()

	delay := policy.initialDelay
	var lastVisible *directoryv1alpha.ServiceAccount
	var lastErr error
	for {
		account, err := get(retryCtx)
		if err == nil && (ready == nil || ready(account)) {
			return account, nil
		}
		if err == nil {
			if account != nil {
				lastVisible = account
			}
			lastErr = fmt.Errorf("service account has not reached the requested state")
		} else {
			lastErr = err
		}
		if retryCtx.Err() != nil {
			return finishServiceAccountReadBack(policy, lastVisible, lastErr, ctx.Err(), retryCtx.Err())
		}
		if err != nil && !coreweave.IsNotFoundError(err) {
			return nil, err
		}

		timer := time.NewTimer(delay)
		select {
		case <-retryCtx.Done():
			timer.Stop()
			return finishServiceAccountReadBack(policy, lastVisible, lastErr, ctx.Err(), retryCtx.Err())
		case <-timer.C:
		}

		if delay < policy.maxDelay {
			delay *= 2
			if delay > policy.maxDelay {
				delay = policy.maxDelay
			}
		}
	}
}

func finishServiceAccountReadBack(
	policy createReadBackPolicy,
	lastVisible *directoryv1alpha.ServiceAccount,
	lastErr, parentErr, retryErr error,
) (*directoryv1alpha.ServiceAccount, error) {
	if parentErr == nil && lastVisible != nil {
		return lastVisible, nil
	}
	return nil, readBackError(policy, "service account", lastErr, parentErr, retryErr)
}

func activeIsConfigured(active types.Bool) bool {
	return !active.IsNull() && !active.IsUnknown()
}

func (r *ServiceAccountResource) setActive(ctx context.Context, name string, active bool) (*directoryv1alpha.ServiceAccount, error) {
	if active {
		return r.client.Directory.ActivateServiceAccount(ctx, &directoryv1alpha.ActivateServiceAccountRequest{Name: &name})
	}
	return r.client.Directory.DeactivateServiceAccount(ctx, &directoryv1alpha.DeactivateServiceAccountRequest{Name: &name})
}

// recoverServiceAccountResponse reads the account after a successful update
// returned the unusable response described by responseErr. The read may be
// served by a replica that lags the writer, so callers use it only for
// attributes that nothing else has confirmed.
func (r *ServiceAccountResource) recoverServiceAccountResponse(
	ctx context.Context,
	name string,
	responseErr error,
) (*directoryv1alpha.ServiceAccount, error) {
	readBack, readErr := readBackServiceAccount(ctx, r.readBackPolicy, func(readCtx context.Context) (*directoryv1alpha.ServiceAccount, error) {
		return r.client.Directory.GetServiceAccount(readCtx, &directoryv1alpha.GetServiceAccountRequest{Name: &name})
	}, nil)
	if readErr != nil {
		return nil, fmt.Errorf("the mutation response was invalid (%w) and the subsequent read failed: %w", responseErr, readErr)
	}
	var readModel ServiceAccountResourceModel
	if err := readModel.setFromProto(readBack); err != nil {
		return nil, fmt.Errorf("the mutation response was invalid (%w) and the subsequent read returned an invalid service account: %w", responseErr, err)
	}
	return readBack, nil
}

// activationResult describes a lifecycle RPC that returned without an error.
type activationResult struct {
	// response is the lifecycle response when it is a valid account that
	// reports its activation state. It is the writer's view of the account.
	response *directoryv1alpha.ServiceAccount
	// readBack is a read that reported the requested state after the RPC
	// returned an unusable response. It may lag the writer for every other
	// attribute.
	readBack *directoryv1alpha.ServiceAccount
	// unapplied explains why the requested state is not confirmed. It is nil
	// when the change was applied.
	unapplied error
}

// applyActive sends the lifecycle RPC for desiredActive. Only the writer can
// confirm the change, so a failed RPC is never recovered by a read, and a
// response that reports the opposite state is final. A read is consulted only
// after a successful RPC whose response is unusable, and must then report the
// requested state for the account identified by uid, when uid is known.
func (r *ServiceAccountResource) applyActive(
	ctx context.Context,
	name, uid string,
	desiredActive bool,
) (activationResult, error) {
	response, err := r.setActive(ctx, name, desiredActive)
	if err != nil {
		// A read cannot show whether a failed write was applied, because a
		// replica may still report the requested state from an earlier change.
		return activationResult{}, err
	}

	var responseModel ServiceAccountResourceModel
	responseErr := responseModel.setFromProto(response)
	if responseErr == nil && !response.HasActive() {
		responseErr = fmt.Errorf("service account activation state is missing")
	}
	if responseErr == nil {
		result := activationResult{response: response}
		if response.GetActive() != desiredActive {
			result.unapplied = fmt.Errorf("its response reported active=%t", response.GetActive())
		}
		return result, nil
	}

	ready := func(account *directoryv1alpha.ServiceAccount) bool {
		var readModel ServiceAccountResourceModel
		return readModel.setFromProto(account) == nil &&
			(uid == "" || account.GetUid() == uid) &&
			account.HasActive() && account.GetActive() == desiredActive
	}
	readBack, readErr := readBackServiceAccount(ctx, r.readBackPolicy, func(readCtx context.Context) (*directoryv1alpha.ServiceAccount, error) {
		return r.client.Directory.GetServiceAccount(readCtx, &directoryv1alpha.GetServiceAccountRequest{Name: &name})
	}, ready)
	if readErr != nil {
		return activationResult{unapplied: fmt.Errorf("its response was unusable (%w) and the subsequent read failed (%w), so the change is unconfirmed", responseErr, readErr)}, nil
	}
	// The read-back hands back its last snapshot when the window closes, so a
	// snapshot that never reported the requested state is not a confirmation.
	if !ready(readBack) {
		return activationResult{unapplied: fmt.Errorf("its response was unusable (%w) and no read reported active=%t within %s, so the change is unconfirmed", responseErr, desiredActive, r.readBackPolicy.timeout)}, nil
	}
	return activationResult{readBack: readBack}, nil
}

// setActivationResult records what the lifecycle RPC sent by Create confirmed.
// The account that came back replaces the other attributes only when the
// create response did not confirm them, and never the display name, which the
// successful create confirmed.
func (m *ServiceAccountResourceModel) setActivationResult(result activationResult, desiredActive, createConfirmed bool) error {
	observed := result.response
	if observed == nil {
		observed = result.readBack
	}
	if observed == nil {
		return nil
	}
	if !createConfirmed {
		displayName := m.DisplayName
		if err := m.setFromProto(observed); err != nil {
			return err
		}
		m.DisplayName = displayName
	}
	// A successful RPC confirms the requested state unless its response, which
	// is the writer's own report, says otherwise.
	m.Active = types.BoolValue(desiredActive)
	if result.response != nil {
		m.Active = types.BoolValue(result.response.GetActive())
	}
	if observed.HasUpdateTime() {
		m.UpdatedAt = timestampValue(observed.GetUpdateTime())
	}
	return nil
}

func (r *ServiceAccountResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data, config ServiceAccountResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	account, err := r.client.Directory.CreateServiceAccount(ctx, data.createRequest())
	if err != nil {
		coreweave.HandleAPIError(ctx, err, &resp.Diagnostics)
		return
	}
	plannedDisplayName := data.DisplayName
	responseErr := data.setFromProto(account)
	responseValid := responseErr == nil
	// Only the create response is the writer's view of the new account. The
	// recovery read below may lag it, for example by still reporting an account
	// that this one replaces, so it confirms neither the UID nor the
	// activation state.
	createdUID := ""
	createdActive := types.BoolNull()
	if responseValid {
		createdUID = data.UID.ValueString()
		createdActive = data.Active
	}
	if !responseValid {
		name := fmt.Sprintf("organizations/%s/serviceAccounts/%s", data.OrganizationID.ValueString(), data.ID.ValueString())
		readBack, readErr := readBackCreated(ctx, r.readBackPolicy, "service account", func(readCtx context.Context) (*directoryv1alpha.ServiceAccount, error) {
			return r.client.Directory.GetServiceAccount(readCtx, &directoryv1alpha.GetServiceAccountRequest{Name: &name})
		})
		if readErr == nil {
			if recoveryErr := data.setFromProto(readBack); recoveryErr == nil {
				// The successful create confirms the planned display name.
				if !plannedDisplayName.IsUnknown() {
					data.DisplayName = plannedDisplayName
				}
				responseValid = true
			} else {
				responseErr = fmt.Errorf("create response was invalid (%w) and the subsequent read returned an invalid service account (%w)", responseErr, recoveryErr)
			}
		} else {
			responseErr = fmt.Errorf("create response was invalid (%w) and the subsequent read failed (%w)", responseErr, readErr)
		}

		if !responseValid {
			// Preserve the deterministic identity so Terraform can refresh or destroy
			// the successfully created account even when both API responses are invalid.
			data.Name = types.StringValue(name)
			data.UID = types.StringNull()
			data.Creator = types.StringNull()
			data.SystemManaged = types.BoolNull()
			data.Active = types.BoolNull()
			data.CreatedAt = types.StringNull()
			data.UpdatedAt = types.StringNull()
			resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
			if resp.Diagnostics.HasError() {
				return
			}
			resp.Diagnostics.AddError(
				"Unable to Read Service Account After Creation",
				fmt.Sprintf("The Directory API created %q, but Terraform could not read it back into a usable state during the %s recovery window: %s. Terraform preserved the canonical name in state, but the error marks the resource as tainted, so the next apply will delete and recreate it. To keep the existing account, run `terraform untaint <resource-address>` and then `terraform apply -refresh-only` to recover its computed attributes before continuing.", name, r.readBackPolicy.timeout, responseErr),
			)
			return
		}
	}

	// The lifecycle RPC is skipped only when the create response itself reports
	// the configured state. A read or an unset field cannot show that it holds.
	if activeIsConfigured(config.Active) && !createdActive.Equal(config.Active) {
		name := data.Name.ValueString()
		desiredActive := config.Active.ValueBool()
		result, updateErr := r.applyActive(ctx, name, createdUID, desiredActive)
		// Until the writer confirms a change, the saved activation state is what
		// the create response reported, or null when it reported none.
		data.Active = createdActive
		if stateErr := data.setActivationResult(result, desiredActive, createdUID != ""); stateErr != nil {
			resp.Diagnostics.AddError("Unexpected API Response", fmt.Sprintf("The Directory API returned an invalid service account after changing its activation state: %s.", stateErr))
			return
		}
		if updateErr != nil {
			resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
			if resp.Diagnostics.HasError() {
				return
			}
			action := "activate"
			if !desiredActive {
				action = "deactivate"
			}
			resp.Diagnostics.AddError(
				"Unable to Set Service Account Activation State",
				fmt.Sprintf("The Directory API created %q, but Terraform could not %s it: %s. Terraform saved the account in state, but this error marks it as tainted. To preserve its UID, run `terraform untaint <resource-address>`; the next `terraform apply` will retry the %s operation in place instead of deleting and recreating the account.", name, action, updateErr, action),
			)
			return
		}
		if result.unapplied != nil {
			resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
			if resp.Diagnostics.HasError() {
				return
			}
			resp.Diagnostics.AddError(
				"Unable to Set Service Account Activation State",
				fmt.Sprintf("The Directory API created %q but did not apply active=%t: %s. Terraform saved the account in state, but this error marks it as tainted. To preserve its UID, run `terraform untaint <resource-address>`; the next `terraform apply` will retry the activation change in place instead of deleting and recreating the account.", name, desiredActive, result.unapplied),
			)
			return
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *ServiceAccountResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data ServiceAccountResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	name := data.Name.ValueString()
	account, err := r.client.Directory.GetServiceAccount(ctx, &directoryv1alpha.GetServiceAccountRequest{Name: &name})
	if err != nil {
		if coreweave.IsNotFoundError(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		coreweave.HandleAPIError(ctx, err, &resp.Diagnostics)
		return
	}
	if err := data.setFromProto(account); err != nil {
		resp.Diagnostics.AddError("Unexpected API Response", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *ServiceAccountResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state, config ServiceAccountResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	name := state.Name.ValueString()
	updateDisplayName := !plan.DisplayName.Equal(state.DisplayName) && !plan.DisplayName.IsUnknown()
	updateActive := activeIsConfigured(config.Active) && activeIsConfigured(plan.Active) && !plan.Active.Equal(state.Active)

	// confirmed is saved when a later step fails. It starts from the prior state
	// and only takes values that the writer confirms during this apply. Reads
	// never feed it, because a replica may lag the writer in either direction.
	confirmed := state

	// account resolves the attributes that the plan left unknown. A planned
	// activation change resolves them from the lifecycle RPC, so the account is
	// read here only when no such change follows: a read that fails or lags
	// must not keep the lifecycle RPC from being sent.
	var account *directoryv1alpha.ServiceAccount
	var err error
	if updateDisplayName {
		updated := &directoryv1alpha.ServiceAccount{Name: name}
		if !plan.DisplayName.IsNull() {
			updated.SetDisplayName(plan.DisplayName.ValueString())
		}
		account, err = r.client.Directory.UpdateServiceAccount(ctx, &directoryv1alpha.UpdateServiceAccountRequest{
			ServiceAccount: updated, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"display_name"}},
		})
		if err != nil {
			coreweave.HandleAPIError(ctx, err, &resp.Diagnostics)
			return
		}
		// The successful RPC confirms the display name even when its response
		// is unusable. A field that the response leaves unset confirms nothing,
		// so it keeps its prior value.
		confirmed.DisplayName = plan.DisplayName
		var updatedModel ServiceAccountResourceModel
		responseErr := updatedModel.setFromProto(account)
		switch {
		case responseErr == nil:
			if account.HasActive() {
				confirmed.Active = updatedModel.Active
			}
			if account.HasUpdateTime() {
				confirmed.UpdatedAt = updatedModel.UpdatedAt
			}
		case !updateActive:
			account, err = r.recoverServiceAccountResponse(ctx, name, responseErr)
		}
	} else if !updateActive {
		// The read resolves computed values that Terraform marks unknown during
		// an update, even when all configured values resolve to a no-op.
		account, err = r.client.Directory.GetServiceAccount(ctx, &directoryv1alpha.GetServiceAccountRequest{Name: &name})
	}
	if err != nil {
		// A display-name update may already have succeeded.
		resp.Diagnostics.Append(resp.State.Set(ctx, &confirmed)...)
		if resp.Diagnostics.HasError() {
			return
		}
		coreweave.HandleAPIError(ctx, err, &resp.Diagnostics)
		return
	}

	// A planned activation change is always sent. No read can show that it is
	// unnecessary, because a replica may already report the planned value from
	// an earlier change.
	if updateActive {
		desiredActive := plan.Active.ValueBool()
		result, updateErr := r.applyActive(ctx, name, confirmed.UID.ValueString(), desiredActive)
		if updateErr != nil {
			// A display-name update may already have succeeded. Persist the latest
			// confirmed representation before reporting the lifecycle failure.
			resp.Diagnostics.Append(resp.State.Set(ctx, &confirmed)...)
			if resp.Diagnostics.HasError() {
				return
			}
			coreweave.HandleAPIError(ctx, updateErr, &resp.Diagnostics)
			return
		}
		if result.unapplied != nil {
			if result.response != nil {
				// The response is the writer's own report of the activation state.
				confirmed.Active = types.BoolValue(result.response.GetActive())
			}
			resp.Diagnostics.Append(resp.State.Set(ctx, &confirmed)...)
			if resp.Diagnostics.HasError() {
				return
			}
			resp.Diagnostics.AddError("Unexpected API Response", fmt.Sprintf("The Directory API did not apply the requested service account activation state: %s.", result.unapplied))
			return
		}
		account = result.response
		if account == nil {
			account = result.readBack
		}
	}
	// Successful updates must preserve every known planned value. API responses
	// only resolve attributes that Terraform left unknown in the plan.
	if err := plan.fillUnknownFromProto(account); err != nil {
		resp.Diagnostics.AddError("Unexpected API Response", fmt.Sprintf("The Directory API returned an invalid service account after update: %s.", err))
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *ServiceAccountResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data ServiceAccountResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	name := data.Name.ValueString()
	_, err := r.client.Directory.DeleteServiceAccount(ctx, &directoryv1alpha.DeleteServiceAccountRequest{Name: &name})
	if err != nil && !coreweave.IsNotFoundError(err) {
		coreweave.HandleAPIError(ctx, err, &resp.Diagnostics)
	}
}

func (r *ServiceAccountResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	organizationID, id, err := parseServiceAccountName(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid Service Account Import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("organization_id"), organizationID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), req.ID)...)
}
