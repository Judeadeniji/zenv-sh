import { zodResolver } from "@hookform/resolvers/zod"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Link, useNavigate } from "@tanstack/react-router"
import { AlertCircle, CheckCircle, Crown, KeyRound, Trash2 } from "lucide-react"
import { useForm } from "react-hook-form"
import { toast } from "sonner"
import { z } from "zod"
import { Alert, AlertDescription } from "#/components/ui/alert"
import { Badge } from "#/components/ui/badge"
import { Button } from "#/components/ui/button"
import {
	Dialog,
	DialogClose,
	DialogContent,
	DialogDescription,
	DialogFooter,
	DialogHeader,
	DialogTitle,
	DialogTrigger,
} from "#/components/ui/dialog"
import { Input } from "#/components/ui/input"
import { Label } from "#/components/ui/label"
import { Spinner } from "#/components/ui/spinner"
import { authClient } from "#/lib/auth-client"
import { mutationKeys, queryKeys } from "#/lib/keys"
import {
	orgKeyGrantsQueryOptions,
	orgKeypairQueryOptions,
	orgMembersQueryOptions,
	orgQueryOptions,
	useDistributeOrgKey,
	useEnsureOrgKeypair,
} from "#/lib/queries/orgs"
import { SettingsDivider, SettingsRow } from "./settings-row"

// ── Schemas ──

const renameSchema = z.object({
	name: z.string().min(1, "Name is required").max(64, "Name too long"),
})

const deleteSchema = z.object({
	confirmation: z.string(),
})

type RenameInput = z.infer<typeof renameSchema>
type DeleteInput = z.infer<typeof deleteSchema>

// ── Component ──

export function OrgSection({ orgId }: { orgId: string }) {
	return (
		<div>
			<RenameRow orgId={orgId} />
			<SettingsDivider />
			<OrgKeyRow orgId={orgId} />
			<SettingsDivider />
			<MembersRow orgId={orgId} />
			<SettingsDivider />
			<DangerRow orgId={orgId} />
		</div>
	)
}

// ── Rename ──

function RenameRow({ orgId }: { orgId: string }) {
	const qc = useQueryClient()
	const { data: org } = useQuery(orgQueryOptions(orgId))
	const orgName = (org as { name?: string })?.name ?? ""

	const form = useForm<RenameInput>({
		resolver: zodResolver(renameSchema),
		values: { name: orgName },
	})

	const rename = useMutation({
		mutationKey: mutationKeys.orgs.rename,
		mutationFn: async (data: RenameInput) => {
			const { error } = await authClient.organization.update({
				data: {
					name: data.name,
				},
				organizationId: orgId,
			})
			if (error) throw new Error(error.message || "Failed to rename organization")
		},
		onSuccess: async () => {
			await qc.invalidateQueries({ queryKey: queryKeys.orgs.all })
			await qc.invalidateQueries({ queryKey: queryKeys.orgs.detail(orgId) })
		},
	})

	return (
		<SettingsRow title="Organization name" description="This name is visible to all members.">
			<form onSubmit={form.handleSubmit((d) => rename.mutate(d))} className="space-y-4">
				{rename.isSuccess && (
					<Alert variant="success">
						<CheckCircle />
						<AlertDescription>Renamed.</AlertDescription>
					</Alert>
				)}
				{rename.error && (
					<Alert variant="danger">
						<AlertCircle />
						<AlertDescription>{rename.error.message}</AlertDescription>
					</Alert>
				)}

				<div className="space-y-1.5">
					<Label htmlFor="org-name" className="text-xs">
						Name
					</Label>
					<Input
						id="org-name"
						{...form.register("name")}
						feedback={form.formState.errors.name ? "error" : undefined}
					/>
					{form.formState.errors.name && (
						<p className="text-xs text-destructive">{form.formState.errors.name.message}</p>
					)}
				</div>

				<Button
					type="submit"
					variant="solid"
					size="sm"
					isLoading={rename.isPending}
					disabled={!form.formState.isDirty}
				>
					Save
				</Button>
			</form>
		</SettingsRow>
	)
}

// ── Organization key ──

function OrgKeyRow({ orgId }: { orgId: string }) {
	const { data: keypair, isLoading: keypairLoading } = useQuery(orgKeypairQueryOptions(orgId))
	const { data: grants } = useQuery(orgKeyGrantsQueryOptions(orgId))
	const ensureKeypair = useEnsureOrgKeypair()
	const distributeKey = useDistributeOrgKey()

	const ungranted = (grants ?? []).filter((m) => !m.has_grant && m.public_key).length

	const handleInitialize = () => {
		ensureKeypair.mutate(
			{ orgId },
			{
				onSuccess: () => toast.success("Organization key initialized"),
				onError: (err) => toast.error(err.message || "Failed to initialize organization key"),
			},
		)
	}

	const handleDistribute = () => {
		distributeKey.mutate(
			{ orgId },
			{
				onSuccess: ({ granted }) =>
					toast.success(
						granted > 0
							? `Shared organization key with ${granted} member${granted === 1 ? "" : "s"}`
							: "All members already have organization key access",
					),
				onError: (err) => toast.error(err.message || "Failed to distribute organization key"),
			},
		)
	}

	return (
		<SettingsRow
			title="Organization key"
			description="Lets members decrypt org-scoped project keys using a per-member wrapped copy of the organization private key. The server only stores public keys and wrapped copies."
		>
			{keypairLoading ? (
				<Spinner />
			) : !keypair ? (
				<div className="space-y-2">
					<p className="text-xs text-muted-foreground">
						This organization has not initialized a client-side keypair yet.
					</p>
					<Button
						variant="outline"
						size="sm"
						onClick={handleInitialize}
						isLoading={ensureKeypair.isPending}
					>
						<KeyRound className="size-3.5" /> Initialize organization key
					</Button>
				</div>
			) : (
				<div className="space-y-2">
					<p className="text-xs text-muted-foreground">
						{ungranted > 0
							? `${ungranted} member${ungranted === 1 ? "" : "s"} still need a wrapped copy of the organization private key.`
							: "All members with vaults have a wrapped copy of the organization private key."}
					</p>
					<Button
						variant="outline"
						size="sm"
						onClick={handleDistribute}
						disabled={ungranted === 0}
						isLoading={distributeKey.isPending}
					>
						<KeyRound className="size-3.5" /> Distribute org key
					</Button>
				</div>
			)}
		</SettingsRow>
	)
}

// ── Members ──

function MembersRow({ orgId }: { orgId: string }) {
	const { data: membersData } = useQuery(orgMembersQueryOptions(orgId))
	const members = membersData?.members ?? []

	return (
		<SettingsRow
			title="Members"
			description={`${members.length} member${members.length !== 1 ? "s" : ""} in this organization. Manage roles and invitations from the Members page.`}
		>
			<div className="space-y-2">
				{members.length === 0 ? (
					<p className="text-sm text-muted-foreground">No members yet.</p>
				) : (
					members.slice(0, 5).map((member) => (
						<div
							key={member.id}
							className="flex items-center justify-between rounded-md border border-border px-3 py-2"
						>
							<span className="text-sm">{member.user.email}</span>
							<Badge variant={member.role === "owner" ? "primary" : "neutral"}>
								{member.role === "owner" && <Crown className="mr-1 size-3" />}
								{member.role}
							</Badge>
						</div>
					))
				)}
				{members.length > 5 && (
					<p className="text-xs text-muted-foreground">and {members.length - 5} more...</p>
				)}
				<Button
					variant="outline"
					size="xs"
					render={<Link to="/orgs/$orgId/members" params={{ orgId }} search={{}} />}
				>
					Manage members
				</Button>
			</div>
		</SettingsRow>
	)
}

// ── Danger Zone ──

function DangerRow({ orgId }: { orgId: string }) {
	const navigate = useNavigate()
	const { data: org } = useQuery(orgQueryOptions(orgId))
	const orgName = (org as { name?: string })?.name ?? ""
	const qc = useQueryClient()

	const form = useForm<DeleteInput>({
		resolver: zodResolver(deleteSchema),
		defaultValues: { confirmation: "" },
	})

	const deleteOrg = useMutation({
		mutationKey: mutationKeys.orgs.delete,
		mutationFn: async () => {
			const { error } = await authClient.organization.delete({
				organizationId: orgId,
			})
			if (error) throw new Error(error.message || "Failed to delete organization")
		},
		onSuccess: async () => {
			await qc.invalidateQueries({ queryKey: queryKeys.orgs.all })
			navigate({ to: "/" })
		},
	})

	const confirmationMatch = form.watch("confirmation") === orgName

	return (
		<SettingsRow
			title="Delete organization"
			description="Permanently delete this organization and all its projects, secrets, tokens, and audit logs. This cannot be undone."
		>
			{deleteOrg.error && (
				<Alert variant="danger" className="mb-4">
					<AlertCircle />
					<AlertDescription>{deleteOrg.error.message}</AlertDescription>
				</Alert>
			)}

			<Dialog>
				<DialogTrigger render={<Button variant="danger" size="sm" />}>
					<Trash2 />
					Delete organization
				</DialogTrigger>
				<DialogContent>
					<DialogHeader>
						<DialogTitle>Delete {orgName}?</DialogTitle>
						<DialogDescription>
							This is permanent. All projects, secrets, service tokens, and audit logs will be
							destroyed.
						</DialogDescription>
					</DialogHeader>

					<form onSubmit={form.handleSubmit(() => deleteOrg.mutate())} className="space-y-4">
						<div className="space-y-1.5">
							<Label htmlFor="delete-confirm" className="text-xs">
								Type <span className="font-mono font-semibold">{orgName}</span> to confirm
							</Label>
							<Input
								id="delete-confirm"
								placeholder={orgName}
								{...form.register("confirmation")}
								autoComplete="off"
							/>
						</div>

						<DialogFooter>
							<DialogClose render={<Button variant="ghost" size="sm" />}>Cancel</DialogClose>
							<Button
								type="submit"
								variant="danger"
								size="sm"
								disabled={!confirmationMatch}
								isLoading={deleteOrg.isPending}
							>
								Delete permanently
							</Button>
						</DialogFooter>
					</form>
				</DialogContent>
			</Dialog>
		</SettingsRow>
	)
}
