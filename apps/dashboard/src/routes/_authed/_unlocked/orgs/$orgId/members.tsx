import { useQuery } from "@tanstack/react-query"
import { createFileRoute, useNavigate } from "@tanstack/react-router"
import type { ColumnDef } from "@tanstack/react-table"
import { KeyRound, Trash2, UserPlus, Users } from "lucide-react"
import { useState } from "react"
import { toast } from "sonner"
import { z } from "zod"
import { DataTable } from "#/components/data-table"
import { InviteMemberDialog } from "#/components/invite-member-dialog"
import { SearchInput } from "#/components/search-input"
import { Avatar } from "#/components/ui/avatar"
import { Badge } from "#/components/ui/badge"
import { Button } from "#/components/ui/button"
import {
	Sheet,
	SheetContent,
	SheetDescription,
	SheetHeader,
	SheetTitle,
} from "#/components/ui/sheet"
import { Spinner } from "#/components/ui/spinner"
import { formatDateTime } from "#/lib/format"
import { meQueryOptions } from "#/lib/queries/auth"
import {
	orgKeyGrantsQueryOptions,
	orgMembersQueryOptions,
	useDistributeOrgKey,
	useRemoveMember,
} from "#/lib/queries/orgs"
import { getInitials } from "#/lib/utils"

const searchSchema = z
	.object({
		limit: z.number().default(50),
		offset: z.number().default(0),
		sortBy: z.string().default("createdAt"),
		sortDir: z.enum(["asc", "desc"]).default("desc"),
		filterField: z.string().default(""),
		filterValue: z.string().default(""),
		filterOperator: z
			.enum([
				"eq",
				"ne",
				"gt",
				"gte",
				"lt",
				"lte",
				"in",
				"not_in",
				"contains",
				"starts_with",
				"ends_with",
			])
			.default("eq"),
	})
	.partial()

export const Route = createFileRoute("/_authed/_unlocked/orgs/$orgId/members")({
	validateSearch: searchSchema,
	component: MembersPage,
})

function MembersPage() {
	const { orgId } = Route.useParams()
	const search = Route.useSearch()
	const navigate = useNavigate({ from: Route.fullPath })

	const { data: me } = useQuery(meQueryOptions)
	const { data, isLoading } = useQuery(orgMembersQueryOptions(orgId, search))
	const { data: orgGrants } = useQuery(orgKeyGrantsQueryOptions(orgId))
	const removeMember = useRemoveMember()
	const distributeOrgKey = useDistributeOrgKey()
	const [selectedMember, setSelectedMember] = useState<MemberRow | null>(null)

	const handleDistributeOrgKey = () => {
		distributeOrgKey.mutate(
			{ orgId },
			{
				onSuccess: ({ granted }) => {
					toast.success(
						granted > 0
							? `Shared the organization key with ${granted} member${granted === 1 ? "" : "s"}`
							: "All members already have organization key access",
					)
				},
				onError: (err) => toast.error(err.message || "Failed to distribute organization key"),
			},
		)
	}

	const members = data?.members ?? []
	const grantByUserId = new Map((orgGrants ?? []).map((grant) => [grant.user_id, grant]))
	const pendingOrgKeyCount = (orgGrants ?? []).filter((grant) => !grant.has_grant).length

	type MemberRow = (typeof members)[number]

	const columns: ColumnDef<MemberRow, unknown>[] = [
		{
			accessorKey: "name",
			header: "Member",
			cell: ({ row }) => {
				const m = row.original.user
				const isMe = m.email === me?.email
				return (
					<div className="flex items-center gap-3">
						<Avatar size="sm" fallback={getInitials(m.name, m.email)} />
						<div>
							<p className="text-sm font-medium">
								{m.name}
								{isMe && <span className="ml-1 text-xs text-muted-foreground">(you)</span>}
							</p>
							<p className="text-xs text-muted-foreground">{m.email}</p>
						</div>
					</div>
				)
			},
		},
		{
			accessorKey: "role",
			header: "Role",
			cell: ({ row }) => (
				<Badge variant={row.original.role === "admin" ? "primary" : "neutral"}>
					{row.original.role}
				</Badge>
			),
		},
		{
			accessorKey: "org_key",
			header: "Org key",
			cell: ({ row }) => {
				const hasOrgKey = grantByUserId.get(row.original.userId)?.has_grant ?? false
				return (
					<Badge variant={hasOrgKey ? "primary" : "warning"}>
						{hasOrgKey ? "Shared" : "Pending"}
					</Badge>
				)
			},
		},
		{
			accessorKey: "created_at",
			header: "Joined",
			cell: ({ row }) => (
				<span className="text-xs text-muted-foreground">
					{formatDateTime(row.original.createdAt.toISOString())}
				</span>
			),
		},
		{
			id: "actions",
			header: "",
			cell: ({ row }) => {
				const isMe = row.original.user.email === me?.email
				if (isMe) return null
				return (
					<div className="text-right">
						<Button
							variant="ghost"
							size="icon-sm"
							className="text-muted-foreground hover:text-destructive"
							onClick={(e) => {
								e.stopPropagation()
								removeMember.mutate({ orgId, memberId: row.original.id })
							}}
						>
							<Trash2 className="size-3.5" />
						</Button>
					</div>
				)
			},
		},
	]

	if (isLoading) {
		return (
			<div>
				<PageHeader />
				<div className="flex items-center justify-center py-20">
					<Spinner />
				</div>
			</div>
		)
	}

	return (
		<div>
			<div className="mb-6 flex items-center justify-between">
				<PageHeader />
				<div className="flex items-center gap-2">
					<Button
						type="button"
						variant="outline"
						size="sm"
						onClick={handleDistributeOrgKey}
						isLoading={distributeOrgKey.isPending}
					>
						<KeyRound className="size-3.5" /> Distribute org key
					</Button>
					<InviteMemberDialog
						orgId={orgId}
						trigger={
							<Button type="button" size="sm">
								<UserPlus /> Invite
							</Button>
						}
					/>
				</div>
			</div>

			{pendingOrgKeyCount > 0 && (
				<div className="mb-4 flex items-center justify-between rounded-lg border border-border bg-muted/30 px-3 py-2 text-xs text-muted-foreground">
					<span>
						{pendingOrgKeyCount} member{pendingOrgKeyCount === 1 ? "" : "s"} joined without a shared
						organization key. Distribute the org key so they can decrypt org-scoped projects.
					</span>
				</div>
			)}

			<div className="mb-4 flex items-center gap-3">
				<SearchInput
					placeholder="Search members..."
					value={search.filterValue}
					onChange={(val) => {
						navigate({
							search: (prev) => ({ ...prev, search: val || undefined, page: 1 }),
							replace: true,
						})
					}}
				/>
			</div>

			<DataTable
				columns={columns}
				data={members}
				onRowClick={(row) => setSelectedMember(row.original)}
				emptyIcon={<Users />}
				emptyTitle="Just you for now"
				emptyDescription="Invite team members to collaborate. Everyone sets up their own vault — no one can see anyone else's Vault Key."
				emptyAction={
					<InviteMemberDialog
						orgId={orgId}
						trigger={
							<Button type="button" size="sm">
								<UserPlus /> Invite a member
							</Button>
						}
					/>
				}
			/>

			<Sheet
				open={!!selectedMember}
				onOpenChange={(open) => {
					if (!open) setSelectedMember(null)
				}}
			>
				<SheetContent>
					<SheetHeader>
						<SheetTitle>{selectedMember?.user.name || "Unnamed"}</SheetTitle>
						<SheetDescription>{selectedMember?.user.email}</SheetDescription>
					</SheetHeader>
					{selectedMember && (
						<div className="space-y-4 px-6 py-4">
							<div>
								<span className="text-xs font-medium text-muted-foreground">Role</span>
								<p className="mt-1">
									<Badge variant={selectedMember.role === "admin" ? "primary" : "neutral"}>
										{selectedMember.role}
									</Badge>
								</p>
							</div>
							<div>
								<span className="text-xs font-medium text-muted-foreground">Organization key</span>
								<p className="mt-1">
									<Badge
										variant={
											grantByUserId.get(selectedMember.userId)?.has_grant ? "primary" : "warning"
										}
									>
										{grantByUserId.get(selectedMember.userId)?.has_grant ? "Shared" : "Pending"}
									</Badge>
								</p>
							</div>
							<div>
								<span className="text-xs font-medium text-muted-foreground">Joined</span>
								<p className="mt-1 text-sm">
									{formatDateTime(selectedMember.createdAt.toISOString())}
								</p>
							</div>
							{selectedMember.user.email !== me?.email && selectedMember.role !== "owner" && (
								<div className="pt-2">
									<Button
										variant="danger"
										size="sm"
										onClick={() => {
											removeMember.mutate({ orgId, memberId: selectedMember.id })
											setSelectedMember(null)
										}}
										isLoading={removeMember.isPending}
									>
										<Trash2 /> Remove member
									</Button>
								</div>
							)}
						</div>
					)}
				</SheetContent>
			</Sheet>
		</div>
	)
}

function PageHeader() {
	return (
		<div>
			<h1 className="text-lg font-semibold">Members</h1>
			<p className="mt-1 text-sm text-muted-foreground">People in your organization.</p>
		</div>
	)
}
