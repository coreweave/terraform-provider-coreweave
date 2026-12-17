package observability

import (
	"context"

	clusterv1beta1 "buf.build/gen/go/coreweave/telemetry-relay/protocolbuffers/go/coreweave/telemetryrelay/svc/cluster/v1beta1"
	typesv1beta1 "buf.build/gen/go/coreweave/telemetry-relay/protocolbuffers/go/coreweave/telemetryrelay/types/v1beta1"
	"buf.build/go/protovalidate"
	"github.com/coreweave/terraform-provider-coreweave/coreweave/observability/internal/endpoint"
	"github.com/coreweave/terraform-provider-coreweave/coreweave/observability/internal/model"
	"github.com/coreweave/terraform-provider-coreweave/coreweave/observability/internal/validation"
	"github.com/coreweave/terraform-provider-coreweave/internal/coretf"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.ResourceWithConfigure      = &S3ForwardingEndpointResource{}
	_ resource.ResourceWithValidateConfig = &S3ForwardingEndpointResource{}
	_ resource.ResourceWithImportState    = &S3ForwardingEndpointResource{}
	_ resource.ResourceWithModifyPlan     = &S3ForwardingEndpointResource{}
)

func NewForwardingEndpointS3Resource() resource.Resource {
	return &S3ForwardingEndpointResource{}
}

type S3ForwardingEndpointResource struct {
	coretf.CoreResource
}

func (r *S3ForwardingEndpointResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_observability_telemetry_relay_endpoint_s3"
}

func (r *S3ForwardingEndpointResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	attributes := endpoint.CommonEndpointSchema(ctx)

	// Named `uri` after the proto field it maps to. It carries an optional key
	// prefix as well as the bucket, so `bucket` would have been a lie.
	attributes["uri"] = schema.StringAttribute{
		MarkdownDescription: "The S3 URI where data is written, in the form `s3://bucket-name/optional/prefix/`.",
		Required:            true,
		Validators: []validator.String{
			stringvalidator.LengthBetween(1, validation.S3URIMaxLength),
			stringvalidator.RegexMatches(validation.S3URIPattern, "must be an s3:// URI with a lowercase bucket name, e.g. s3://my-bucket/prefix/"),
		},
	}

	attributes["region"] = schema.StringAttribute{
		MarkdownDescription: "The region where the bucket is located. Required for AWS S3; for S3-compatible stores use the store's own region value.",
		Required:            true,
		Validators: []validator.String{
			stringvalidator.LengthBetween(1, validation.S3RegionMaxLength),
		},
	}

	attributes["credentials"] = s3CredentialsAttribute()

	resp.Schema = schema.Schema{
		MarkdownDescription: "CoreWeave Telemetry Relay S3 forwarding endpoint. Forwards telemetry data to an S3-compatible bucket.\n\n## Rotating credentials\n\nCredential attributes are write-only: Terraform sends them on apply but never stores them, so they are null in both plan and state and **changing one cannot produce a diff on its own**. Use `credentials_version` to signal a rotation — increment it in the same apply that changes a credential value, and the new credentials are sent. Change a credential without incrementing it and the apply is a silent no-op: the previously stored credentials stay in place. S3 endpoints require credentials, so they cannot be removed once set; leaving the block unchanged preserves them.",
		Attributes:          attributes,
	}
}

// buildS3CreateRequest assembles the CreateEndpointRequest from a model whose
// credentials came from the config, so ValidateConfig checks the same message
// Create sends — including the request's message-level CEL rule that S3
// endpoints must have credentials.
func buildS3CreateRequest(data model.ForwardingEndpointS3) (*clusterv1beta1.CreateEndpointRequest, diag.Diagnostics) {
	var diagnostics diag.Diagnostics

	endpointMsg, diags := data.ToMsg()
	diagnostics.Append(diags...)
	if diagnostics.HasError() {
		return nil, diagnostics
	}

	createReq := &clusterv1beta1.CreateEndpointRequest{
		Ref:  endpointMsg.GetRef(),
		Spec: endpointMsg.GetSpec(),
	}
	if creds := getS3Credentials(data); creds != nil {
		createReq.SetS3(creds)
	}

	return createReq, diagnostics
}

func (r *S3ForwardingEndpointResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	// Whether the block is present does not depend on any value being known, so
	// this check runs before the fully-known gate below. Behind it, a config
	// that omits credentials while anything else is still unknown — a key from a
	// resource that does not exist yet — would skip validation entirely and fail
	// at apply against the server's CEL rule instead.
	//
	// S3 credentials are mandatory at create and can never be cleared; the
	// request carries a message-level CEL rule for each half. Say so here, at
	// the attribute, rather than letting the server's CEL message surface.
	var credentials types.Object
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("credentials"), &credentials)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if credentials.IsNull() {
		resp.Diagnostics.AddAttributeError(
			path.Root("credentials"),
			"Missing S3 credentials",
			"S3 forwarding endpoints require credentials. They are mandatory at creation and cannot be removed afterwards; to stop using these credentials, replace the endpoint.",
		)
		return
	}

	// Before Config.Get, not after: an unknown credentials object cannot be
	// decoded into the pointer model at all.
	if !req.Config.Raw.IsFullyKnown() {
		return
	}

	var data model.ForwardingEndpointS3
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// No validateCredentialsVersion call here: the mandatory-credentials check
	// above returns on a null block, so a counter without credentials cannot
	// reach this point for S3.

	createReq, diagnostics := buildS3CreateRequest(data)
	resp.Diagnostics.Append(diagnostics...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := protovalidate.Validate(createReq); err != nil {
		resp.Diagnostics.AddError("Validation Error", err.Error())
	}
}

// ModifyPlan refuses a uri edit that would preserve the stored credentials. A
// key-prefix change is enough; the secret itself need not change.
func (r *S3ForwardingEndpointResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	// Null state is Create, null plan is Destroy. Neither moves an address.
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}

	replacing, deferred := endpoint.PlanReplacesEndpoint(ctx, req, &resp.Diagnostics)
	if resp.Diagnostics.HasError() || deferred || replacing {
		return
	}

	endpoint.CheckAddressChange(ctx, req, resp, path.Root("uri"))
}

func (r *S3ForwardingEndpointResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("slug"), req, resp)
}

func getS3Credentials(data model.ForwardingEndpointS3) *typesv1beta1.S3Credentials {
	if data.Credentials == nil {
		return nil
	}

	return data.Credentials.ToMsg()
}

func (r *S3ForwardingEndpointResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	// Read the config first: write-only attributes are stripped from the plan,
	// so the config is the only place the credential values survive.
	var config model.ForwardingEndpointS3
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	createReq, diags := buildS3CreateRequest(config)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	var data model.ForwardingEndpointS3
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	timeout, diags := data.Timeouts.Create(ctx, endpoint.EndpointTimeout)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	created, diags := endpoint.CreateEndpoint(ctx, r.Client, createReq)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Save state before polling so a poll failure cannot orphan the endpoint.
	resp.Diagnostics.Append(data.Set(created)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	ready, diags := endpoint.AwaitEndpointReady(ctx, r.Client, createReq.GetRef())
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(data.Set(ready)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *S3ForwardingEndpointResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data model.ForwardingEndpointS3
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	current := endpoint.ReadEndpoint(ctx, r.Client, data.Slug.ValueString(), &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	// Deleted out of band: drop it from state so the next plan re-creates it.
	if current == nil {
		resp.State.RemoveResource(ctx)
		return
	}

	if current.Spec.WhichConfig() != typesv1beta1.ForwardingEndpointSpec_S3_case {
		resp.Diagnostics.AddError("Invalid Endpoint Type", "The endpoint is not an S3 endpoint")
		return
	}

	resp.Diagnostics.Append(data.Set(current)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *S3ForwardingEndpointResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	// Credentials come from the config: write-only attributes are null in the
	// plan, so reading them from there sent empty strings the API rejects.
	var config model.ForwardingEndpointS3
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var state model.ForwardingEndpointS3
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var data model.ForwardingEndpointS3
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	timeout, diags := data.Timeouts.Update(ctx, endpoint.EndpointTimeout)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	endpointMsg, diagnostics := data.ToMsg()
	resp.Diagnostics.Append(diagnostics...)
	if resp.Diagnostics.HasError() {
		return
	}

	updateReq := &clusterv1beta1.UpdateEndpointRequest{
		Ref:  endpointMsg.GetRef(),
		Spec: endpointMsg.GetSpec(),
	}

	status := endpoint.CredentialStatus{
		ConfigHasBlock:       config.Credentials != nil,
		StateHasBlock:        state.Credentials != nil,
		ServerHasCredentials: state.CredentialsConfigured.ValueBool(),
		PriorVersion:         state.CredentialsVersion,
		ConfigVersion:        config.CredentialsVersion,
	}
	action := endpoint.CredentialAction(status)

	resp.Diagnostics.Append(endpoint.AddressChangeDiagnostics(path.Root("uri"), !state.URI.Equal(data.URI), status)...)
	if resp.Diagnostics.HasError() {
		return
	}
	updateReq.SetCredentialAction(action)

	// CLEAR is unreachable here: ValidateConfig requires a credentials block on
	// every S3 endpoint, matching the request's CEL rule
	// "credentials cannot be cleared for S3 endpoints".
	if endpoint.CarriesCredentialPayload(action) {
		updateReq.SetS3(getS3Credentials(config))
	}

	updated, diags := endpoint.UpdateEndpoint(ctx, r.Client, updateReq)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Save state before polling so a poll failure doesn't leave state describing
	// the pre-update endpoint.
	resp.Diagnostics.Append(data.Set(updated)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	ready, diags := endpoint.AwaitEndpointReady(ctx, r.Client, updateReq.GetRef())
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(data.Set(ready)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *S3ForwardingEndpointResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data model.ForwardingEndpointS3
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	timeout, diags := data.Timeouts.Delete(ctx, endpoint.EndpointTimeout)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	resp.Diagnostics.Append(endpoint.DeleteEndpoint(ctx, r.Client, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.State.RemoveResource(ctx)
}

// s3CredentialsAttribute returns a reusable S3 credentials schema.
//
// Optional in the schema but mandatory today: ValidateConfig rejects a config
// without it. Mandatory-ness belongs to the auth mode rather than the schema —
// workload identity derives credentials from the connector's own JWT and stores
// none — so marking this Required would have to be undone, which is the
// breaking direction, once an auth_mode discriminator exists.
func s3CredentialsAttribute() schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		MarkdownDescription: "AWS credentials for S3 bucket access. Required: S3 endpoints cannot be created without credentials, and credentials cannot be removed afterwards.",
		Optional:            true,
		Attributes: map[string]schema.Attribute{
			"access_key_id": schema.StringAttribute{
				MarkdownDescription: "AWS Access Key ID for S3 authentication.",
				Required:            true,
				Sensitive:           true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(validation.S3AccessKeyIDMinLength, validation.S3AccessKeyIDMaxLength),
					stringvalidator.RegexMatches(validation.S3AccessKeyIDPat, "must contain only uppercase letters and digits"),
				},
				// The API never returns credentials, so nothing can be read back into
				// state. WriteOnly matches every other credential attribute; flipping it
				// later would be breaking in either direction.
				WriteOnly: true,
			},
			"secret_access_key": schema.StringAttribute{
				MarkdownDescription: "AWS Secret Access Key for S3 authentication.",
				Required:            true,
				Sensitive:           true,
				WriteOnly:           true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, validation.S3SecretAccessKeyMaxLength),
				},
			},
			"session_token": schema.StringAttribute{
				MarkdownDescription: "AWS Session Token for temporary S3 credentials (optional).",
				Optional:            true,
				Sensitive:           true,
				WriteOnly:           true,
				Validators: []validator.String{
					stringvalidator.LengthAtMost(validation.S3SessionTokenMaxLength),
				},
			},
		},
	}
}
