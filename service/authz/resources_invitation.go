package authz

var InvitationManage = Permission{Resource: "invitation", Action: ActionWrite}

func init() {
	RegisterResource(ResourceDefinition{Resource: InvitationManage.Resource, LabelKey: "Invitations", Actions: []ActionDefinition{{
		Action: ActionWrite, LabelKey: "Manage invitations", DescriptionKey: "Issue invitations and approve account grants."}}})
}
