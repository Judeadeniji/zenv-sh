import { zodResolver } from "@hookform/resolvers/zod"
import { AlertCircle } from "lucide-react"
import { useState } from "react"
import { Controller, useForm } from "react-hook-form"
import { toast } from "sonner"
import { Alert, AlertDescription } from "#/components/ui/alert"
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
import { OneTimeDisplay } from "#/components/ui/one-time-display"
import {
	Select,
	SelectContent,
	SelectItem,
	SelectTrigger,
	SelectValue,
} from "#/components/ui/select"
import { useCreateToken } from "#/lib/queries/tokens"
import { type CreateTokenInput, createTokenSchema } from "#/lib/schemas/secrets"
import { useNavStore } from "#/lib/stores/nav"

interface CreateTokenDialogProps {
	projectId: string
	trigger: React.ReactElement
}

export function CreateTokenDialog({ projectId, trigger }: CreateTokenDialogProps) {
	const environment = useNavStore((s) => s.activeEnvironment)
	const [open, setOpen] = useState(false)
	const [createdToken, setCreatedToken] = useState<string | null>(null)
	const create = useCreateToken()

	const form = useForm<CreateTokenInput>({
		resolver: zodResolver(createTokenSchema),
		defaultValues: { name: "", permission: "read" },
	})

	const onSubmit = (data: CreateTokenInput) => {
		create.mutate(
			{ projectId, environment, ...data },
			{
				onSuccess: (res) => {
					const token = (res as { token?: string })?.token
					if (token) {
						setCreatedToken(token)
						toast.success(`Created token ${data.name}`)
					} else {
						setOpen(false)
						form.reset()
					}
				},
				onError: (err) => toast.error(err.message || "Failed to create token"),
			},
		)
	}

	const handleClose = () => {
		setOpen(false)
		setCreatedToken(null)
		form.reset()
	}

	return (
		<Dialog
			open={open}
			onOpenChange={(v) => {
				if (!v) handleClose()
				else setOpen(true)
			}}
		>
			<DialogTrigger render={trigger} nativeButton={true} />
			<DialogContent>
				{createdToken ? (
					<>
						<DialogHeader>
							<DialogTitle>Token created</DialogTitle>
							<DialogDescription>
								Copy this token now — you won't be able to see it again.
							</DialogDescription>
						</DialogHeader>
						<div className="py-4">
							<OneTimeDisplay value={createdToken} label="Service Token" />
						</div>
						<DialogFooter>
							<Button variant="solid" size="sm" onClick={handleClose}>
								Done
							</Button>
						</DialogFooter>
					</>
				) : (
					<>
						<DialogHeader>
							<DialogTitle>Create a service token</DialogTitle>
							<DialogDescription>
								Tokens give your applications programmatic access to secrets.
							</DialogDescription>
						</DialogHeader>

						<form onSubmit={form.handleSubmit(onSubmit)} className="grid gap-4 py-2">
							{create.error && (
								<Alert variant="danger">
									<AlertCircle />
									<AlertDescription>{create.error.message}</AlertDescription>
								</Alert>
							)}

							<div className="space-y-1.5">
								<Label htmlFor="token-name" className="text-xs">
									Name
								</Label>
								<Input
									id="token-name"
									placeholder="ci-deploy"
									{...form.register("name")}
									feedback={form.formState.errors.name ? "error" : undefined}
									autoFocus
								/>
								{form.formState.errors.name && (
									<p className="text-xs text-destructive">{form.formState.errors.name.message}</p>
								)}
							</div>

							<div className="space-y-1.5">
								<Label className="text-xs">Permission</Label>
								<Controller
									control={form.control}
									name="permission"
									render={({ field }) => (
										<Select value={field.value} onValueChange={field.onChange}>
											<SelectTrigger>
												<SelectValue />
											</SelectTrigger>
											<SelectContent>
												<SelectItem value="read">Read only</SelectItem>
												<SelectItem value="create">Create only</SelectItem>
												<SelectItem value="update">Update only</SelectItem>
												<SelectItem value="delete">Delete only</SelectItem>
												<SelectItem value="write">Write (create + update + delete)</SelectItem>
												<SelectItem value="read_write">Read &amp; write (full access)</SelectItem>
											</SelectContent>
										</Select>
									)}
								/>
							</div>

							<DialogFooter>
								<DialogClose>
									<Button variant="ghost" size="sm" type="button">
										Cancel
									</Button>
								</DialogClose>
								<Button type="submit" variant="solid" size="sm" isLoading={create.isPending}>
									Create token
								</Button>
							</DialogFooter>
						</form>
					</>
				)}
			</DialogContent>
		</Dialog>
	)
}
