import { useState } from "react"
import { createFileRoute, Navigate, useNavigate } from "@tanstack/react-router"
import { useForm } from "react-hook-form"
import { zodResolver } from "@hookform/resolvers/zod"
import { useQuery, useQueryClient } from "@tanstack/react-query"
import { z } from "zod"
import { encrypt, hashName } from "@zenv-sh/amnesia"
import { toast } from "sonner"
import {
	AlertCircle,
	ArrowRight,
	Building2,
	Check,
	FileUp,
	FolderKey,
	UserPlus,
} from "lucide-react"
import {
	CardBox,
	Card,
	CardHeader,
	CardTitle,
	CardDescription,
	CardContent,
} from "#/components/ui/card"
import { Alert, AlertDescription } from "#/components/ui/alert"
import { Button } from "#/components/ui/button"
import { Input } from "#/components/ui/input"
import { Textarea } from "#/components/ui/textarea"
import { Label } from "#/components/ui/label"
import { Separator } from "#/components/ui/separator"
import { Spinner } from "#/components/ui/spinner"
import { parseEnv } from "#/components/import-secrets-dialog"
import { authClient } from "#/lib/auth-client"
import { api } from "#/lib/api-client"
import { toBase64 } from "#/lib/encoding"
import { queryKeys } from "#/lib/keys"
import {
	onboardingQueryOptions,
	onboardingStepPath,
	useUpdateOnboarding,
	type OnboardingState,
} from "#/lib/queries/onboarding"
import { useCreateOrg } from "#/lib/queries/orgs"
import { useCreateProject, useProjectDEK } from "#/lib/queries/projects"
import {
	createOrgSchema,
	createProjectSchema,
	type CreateOrgInput,
	type CreateProjectInput,
} from "#/lib/schemas/onboarding"
import { useNavStore } from "#/lib/stores/nav"

type OnboardingStepName = "invite" | "org" | "project" | "import"

const importSchema = z.object({
	content: z.string().min(1, "Paste secrets to import"),
})

export const Route = createFileRoute("/_authed/_unlocked/onboarding/$step")({
	component: OnboardingStepPage,
})

function OnboardingStepPage() {
	const { step } = Route.useParams()
	const { data: state } = useQuery(onboardingQueryOptions())

	if (!state) {
		return (
			<div className="flex min-h-[40vh] items-center justify-center">
				<Spinner />
			</div>
		)
	}

	const canonicalPath = onboardingStepPath(state.step)
	const currentPath = `/onboarding/${step}`
	if (canonicalPath !== currentPath) {
		return <Navigate to={canonicalPath} />
	}

	const currentStep = step as OnboardingStepName

	switch (currentStep) {
		case "invite":
			return (
				<OnboardingShell step="invite">
					<InviteStep state={state} />
				</OnboardingShell>
			)
		case "org":
			return (
				<OnboardingShell step="org">
					<OrgStep state={state} />
				</OnboardingShell>
			)
		case "project":
			return (
				<OnboardingShell step="project">
					<ProjectStep state={state} />
				</OnboardingShell>
			)
		case "import":
			return (
				<OnboardingShell step="import">
					<ImportStep state={state} />
				</OnboardingShell>
			)
		default:
			return <Navigate to={canonicalPath} />
	}
}

// ── Shell ──

const STEP_META: Record<
	OnboardingStepName,
	{ title: string; description: string; icon: typeof Building2 }
> = {
	invite: {
		title: "Join your organization",
		description: "You've been invited to collaborate on zEnv.",
		icon: UserPlus,
	},
	org: {
		title: "Create your organization",
		description: "Organizations group your team and projects together.",
		icon: Building2,
	},
	project: {
		title: "Create your first project",
		description: "Projects contain your secrets, organized by environment.",
		icon: FolderKey,
	},
	import: {
		title: "Import secrets",
		description:
			"Paste secrets to import. Supports KEY=VALUE format. You can always do this later.",
		icon: FileUp,
	},
}

function OnboardingShell({
	step,
	children,
	footer,
}: {
	step: OnboardingStepName
	children: React.ReactNode
	footer?: React.ReactNode
}) {
	const steps =
		step === "invite"
			? [{ key: "invite", label: "Invitation" }]
			: [
					{ key: "org", label: "Organization" },
					{ key: "project", label: "Project" },
					{ key: "import", label: "Import" },
				]
	const currentIdx = steps.findIndex((s) => s.key === step)
	const meta = STEP_META[step]
	const StepIcon = meta.icon

	return (
		<div className="flex min-h-[calc(100vh-8rem)] flex-col items-center justify-center px-4 py-8">
			{/* Progress */}
			<div className="mb-8 flex items-center justify-center gap-2">
				{steps.map((s, i) => (
					<div key={s.key} className="flex items-center gap-2">
						<div
							className={`flex h-6 w-6 items-center justify-center rounded-full text-xs font-medium ${
								i <= currentIdx
									? "bg-primary text-primary-foreground"
									: "bg-muted text-muted-foreground"
							}`}
						>
							{i < currentIdx ? <Check className="size-3" /> : i + 1}
						</div>
						<span
							className={`text-xs ${i <= currentIdx ? "text-foreground" : "text-muted-foreground"}`}
						>
							{s.label}
						</span>
						{i < steps.length - 1 && <Separator className="w-6" />}
					</div>
				))}
			</div>

			<div className="w-full max-w-100">
				<CardBox>
					<Card className="p-0">
						<CardHeader className="px-6 pt-6 text-center">
							<div className="mx-auto mb-2 flex h-8 w-8 items-center justify-center rounded-lg bg-primary text-primary-foreground">
								<StepIcon className="size-4" />
							</div>
							<CardTitle>{meta.title}</CardTitle>
							<CardDescription className="text-xs">{meta.description}</CardDescription>
						</CardHeader>

						<CardContent className="px-6 pt-4 pb-6">{children}</CardContent>

						{footer && (
							<div className="border-t border-border bg-muted/30 px-6 py-3 text-center text-xs text-muted-foreground">
								{footer}
							</div>
						)}
					</Card>
				</CardBox>
			</div>
		</div>
	)
}

// ── Invite ──

function InviteStep({ state }: { state: OnboardingState }) {
	const navigate = useNavigate()
	const qc = useQueryClient()
	const updateOnboarding = useUpdateOnboarding()
	const [accepting, setAccepting] = useState(false)
	const [error, setError] = useState<string | null>(null)
	const invitationId = state.invitation_id

	const handleAccept = async () => {
		if (!invitationId) return
		setError(null)
		setAccepting(true)
		try {
			const result = await authClient.organization.acceptInvitation({ invitationId })
			if (result.error) {
				const status = (result.error as { status?: number }).status
				// Expired, already accepted, or addressed to another email — clear
				// the stored invitation so the user can continue into org setup.
				if (status === 400 || status === 403 || status === 404) {
					const next = await updateOnboarding.mutateAsync({ invitation_id: "" })
					toast.error(
						"This invitation is no longer valid. You can create your own organization instead.",
					)
					navigate({ href: onboardingStepPath(next.step) })
					return
				}
				throw new Error(result.error.message ?? "Failed to accept invitation")
			}

			const invitation = result.data?.invitation as
				| { organizationId?: string }
				| undefined
			const member = result.data?.member as { organizationId?: string } | undefined
			const orgId = invitation?.organizationId ?? member?.organizationId
			if (!orgId) throw new Error("Invitation is missing an organization")

			const next = await updateOnboarding.mutateAsync({
				org_id: orgId,
				project_skipped: true,
			})
			await Promise.all([
				qc.invalidateQueries({ queryKey: queryKeys.orgs.all }),
				qc.invalidateQueries({ queryKey: queryKeys.auth.me }),
			])
			toast.success(
				"Joined the organization. An admin needs to distribute the organization key before you can open org-scoped projects.",
			)
			navigate({ href: onboardingStepPath(next.step) })
		} catch (err) {
			setError(err instanceof Error ? err.message : "Failed to accept invitation")
		} finally {
			setAccepting(false)
		}
	}

	const handleDecline = async () => {
		setError(null)
		try {
			const next = await updateOnboarding.mutateAsync({ invitation_id: "" })
			navigate({ href: onboardingStepPath(next.step) })
		} catch (err) {
			setError(err instanceof Error ? err.message : "Failed to update onboarding state")
		}
	}

	return (
		<div className="grid gap-3">
			{error && (
				<Alert variant="danger">
					<AlertCircle />
					<AlertDescription>{error}</AlertDescription>
				</Alert>
			)}

			<p className="text-center text-xs text-muted-foreground">
				Accept the invitation to skip creating an organization and project. You can add
				projects later.
			</p>

			<Button
				type="button"
				variant="solid"
				isLoading={accepting || updateOnboarding.isPending}
				onClick={handleAccept}
				className="w-full"
			>
				Accept invitation
				<ArrowRight />
			</Button>

			<button
				type="button"
				onClick={handleDecline}
				disabled={accepting || updateOnboarding.isPending}
				className="text-xs text-muted-foreground underline-offset-4 hover:text-foreground hover:underline disabled:opacity-50"
			>
				Decline and create my own organization
			</button>
		</div>
	)
}

// ── Org ──

function OrgStep({ state }: { state: OnboardingState }) {
	const navigate = useNavigate()
	const createOrg = useCreateOrg()
	const updateOnboarding = useUpdateOnboarding()
	const [error, setError] = useState<string | null>(null)
	const isLoading = createOrg.isPending || updateOnboarding.isPending

	const form = useForm<CreateOrgInput>({
		resolver: zodResolver(createOrgSchema),
		defaultValues: { name: "" },
	})

	const onSubmit = async (data: CreateOrgInput) => {
		setError(null)
		try {
			const org = await createOrg.mutateAsync({
				name: data.name,
				runId: state.run_id,
			})
			if (!org.id) throw new Error("Organization id missing from response")
			const next = await updateOnboarding.mutateAsync({ org_id: org.id })
			navigate({ href: onboardingStepPath(next.step) })
		} catch (err) {
			setError(err instanceof Error ? err.message : "Failed to create organization")
		}
	}

	const errorMessage = error || createOrg.error?.message || updateOnboarding.error?.message

	return (
		<form onSubmit={form.handleSubmit(onSubmit)} className="grid gap-3">
			{errorMessage && (
				<Alert variant="danger">
					<AlertCircle />
					<AlertDescription>{errorMessage}</AlertDescription>
				</Alert>
			)}

			<div className="space-y-2">
				<Label htmlFor="org-name" className="text-xs block">
					Organization name
				</Label>
				<Input
					id="org-name"
					placeholder="Acme Inc"
					{...form.register("name")}
					feedback={form.formState.errors.name ? "error" : undefined}
					autoFocus
				/>
				{form.formState.errors.name && (
					<p className="text-xs text-destructive">{form.formState.errors.name.message}</p>
				)}
			</div>

			<Button type="submit" variant="solid" isLoading={isLoading} className="mt-1 w-full">
				Continue
				<ArrowRight />
			</Button>
		</form>
	)
}

// ── Project ──

function ProjectStep({ state }: { state: OnboardingState }) {
	const navigate = useNavigate()
	const createProject = useCreateProject()
	const updateOnboarding = useUpdateOnboarding()
	const [error, setError] = useState<string | null>(null)
	const [localPendingId, setLocalPendingId] = useState<string | undefined>(undefined)
	const isLoading = createProject.isPending || updateOnboarding.isPending

	const form = useForm<CreateProjectInput>({
		resolver: zodResolver(createProjectSchema),
		defaultValues: { name: "" },
	})

	const onSubmit = async (data: CreateProjectInput) => {
		if (!state.org_id) {
			setError("Organization is missing. Reload and try again.")
			return
		}
		setError(null)
		try {
			// Persist a client-generated project UUID before creating the project
			// so a refresh or network failure can retry with the same id and the
			// backend can return the existing project idempotently.
			let projectId = state.pending_project_id ?? localPendingId
			if (!projectId) {
				projectId = crypto.randomUUID()
				setLocalPendingId(projectId)
				await updateOnboarding.mutateAsync({ pending_project_id: projectId })
			}

			const project = await createProject.mutateAsync({
				name: data.name,
				orgId: state.org_id,
				projectId,
			})
			const next = await updateOnboarding.mutateAsync({
				project_id: project.id ?? projectId,
			})
			navigate({ href: onboardingStepPath(next.step) })
		} catch (err) {
			setError(err instanceof Error ? err.message : "Failed to create project")
		}
	}

	const handleSkip = async () => {
		setError(null)
		try {
			const next = await updateOnboarding.mutateAsync({ project_skipped: true })
			navigate({ href: onboardingStepPath(next.step) })
		} catch (err) {
			setError(err instanceof Error ? err.message : "Failed to skip project setup")
		}
	}

	const errorMessage = error || createProject.error?.message || updateOnboarding.error?.message

	return (
		<>
			<form onSubmit={form.handleSubmit(onSubmit)} className="grid gap-3">
				{errorMessage && (
					<Alert variant="danger">
						<AlertCircle />
						<AlertDescription>{errorMessage}</AlertDescription>
					</Alert>
				)}

				<div className="space-y-1.5">
					<Label htmlFor="project-name" className="text-xs">
						Project name
					</Label>
					<Input
						id="project-name"
						placeholder="my-app"
						{...form.register("name")}
						feedback={form.formState.errors.name ? "error" : undefined}
						autoFocus
					/>
					{form.formState.errors.name && (
						<p className="text-xs text-destructive">{form.formState.errors.name.message}</p>
					)}
					<p className="text-xs text-muted-foreground">
						Lowercase letters, numbers, and hyphens.
					</p>
				</div>

				<Button type="submit" variant="solid" isLoading={isLoading} className="mt-1 w-full">
					Continue
					<ArrowRight />
				</Button>
			</form>

			<div className="mt-4 border-t border-border pt-3 text-center">
				<button
					type="button"
					onClick={handleSkip}
					disabled={isLoading}
					className="text-xs text-muted-foreground underline-offset-4 hover:text-foreground hover:underline disabled:opacity-50"
				>
					Skip for now
				</button>
			</div>
		</>
	)
}

// ── Import ──

function ImportStep({ state }: { state: OnboardingState }) {
	const navigate = useNavigate()
	const qc = useQueryClient()
	const updateOnboarding = useUpdateOnboarding()
	const projectId = state.project_id ?? ""
	const {
		data: projectDEK,
		isLoading: dekLoading,
		error: dekError,
	} = useProjectDEK(projectId)
	const activeEnvironment = useNavStore((s) => s.activeEnvironment)
	const environment = (
		["development", "staging", "production"].includes(activeEnvironment)
			? activeEnvironment
			: "development"
	) as "development" | "staging" | "production"

	const [importing, setImporting] = useState(false)
	const [error, setError] = useState<string | null>(null)
	const [result, setResult] = useState<{
		imported: number
		skipped: number
		failed: number
	} | null>(null)

	const form = useForm<{ content: string }>({
		resolver: zodResolver(importSchema),
		defaultValues: { content: "" },
	})

	const onSubmit = async (data: { content: string }) => {
		if (!projectDEK) {
			setError("Project encryption key is not ready yet. Please try again.")
			return
		}
		setError(null)
		const entries = parseEnv(data.content)
		if (entries.length === 0) {
			setError("No valid key=value pairs found")
			return
		}

		setImporting(true)
		setResult(null)
		let imported = 0
		let skipped = 0
		let failed = 0

		for (const entry of entries) {
			try {
				const nameHashBytes = await hashName(entry.name, projectDEK)
				const payload = new TextEncoder().encode(
					JSON.stringify({ name: entry.name, value: entry.value }),
				)
				const { ciphertext, nonce } = await encrypt(payload, projectDEK)
				const { response } = await api().POST("/secrets", {
					body: {
						project_id: projectId,
						environment,
						name_hash: toBase64(nameHashBytes),
						ciphertext: toBase64(ciphertext),
						nonce: toBase64(nonce),
					},
				})
				if (response.status === 409) skipped++
				else if (!response.ok) failed++
				else imported++
			} catch {
				failed++
			}
		}

		setResult({ imported, skipped, failed })
		if (failed > 0) {
			setImporting(false)
			setError(
				"Some secrets could not be imported. Retry to continue — duplicates are skipped automatically.",
			)
			return
		}

		try {
			const next = await updateOnboarding.mutateAsync({
				import_completed_at: new Date().toISOString(),
			})
			await qc.invalidateQueries({ queryKey: queryKeys.secrets.list(projectId) })
			toast.success(
				`Imported ${imported} secret${imported === 1 ? "" : "s"}${
					skipped > 0 ? ` (${skipped} skipped)` : ""
				}`,
			)
			navigate({ href: onboardingStepPath(next.step) })
		} catch (err) {
			setError(err instanceof Error ? err.message : "Failed to finish import")
		} finally {
			setImporting(false)
		}
	}

	const handleSkip = async () => {
		setError(null)
		try {
			const next = await updateOnboarding.mutateAsync({ import_skipped: true })
			navigate({ href: onboardingStepPath(next.step) })
		} catch (err) {
			setError(err instanceof Error ? err.message : "Failed to skip import")
		}
	}

	const errorMessage =
		error ||
		dekError?.message ||
		updateOnboarding.error?.message ||
		form.formState.errors.content?.message

	return (
		<>
			<form onSubmit={form.handleSubmit(onSubmit)} className="grid gap-3">
				{errorMessage && (
					<Alert variant="danger">
						<AlertCircle />
						<AlertDescription>{errorMessage}</AlertDescription>
					</Alert>
				)}

				<div className="space-y-2">
					<Label htmlFor="env-import" className="text-xs">
						Secrets
					</Label>
					<Textarea
						id="env-import"
						placeholder={"api-key=sk_live_...\ndb-password=s3cret\n# Comments are ignored"}
						className="min-h-30 font-mono text-xs"
						{...form.register("content")}
					/>
					<p className="text-xs text-muted-foreground">
						Each line should be in key=value format. Comments (#) and empty lines are
						ignored. Your secrets are encrypted in your browser before upload.
					</p>
				</div>

				{result && (
					<p className="text-xs text-muted-foreground">
						{result.imported} imported
						{result.skipped > 0 ? ` · ${result.skipped} already existed` : ""}
						{result.failed > 0 ? ` · ${result.failed} failed` : ""}
					</p>
				)}

				<Button
					type="submit"
					variant="solid"
					isLoading={importing || updateOnboarding.isPending}
					disabled={dekLoading || !projectDEK}
					className="mt-1 w-full"
				>
					Import and finish
					<ArrowRight />
				</Button>
			</form>

			<div className="mt-4 border-t border-border pt-3 text-center">
				<button
					type="button"
					onClick={handleSkip}
					disabled={importing || updateOnboarding.isPending}
					className="text-xs text-muted-foreground underline-offset-4 hover:text-foreground hover:underline disabled:opacity-50"
				>
					Skip for now
				</button>
			</div>
		</>
	)
}
