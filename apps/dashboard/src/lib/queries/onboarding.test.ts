import { describe, expect, it } from "vitest"
import { onboardingStepPath } from "#/lib/queries/onboarding"

describe("onboardingStepPath", () => {
	it("maps steps to canonical routes", () => {
		expect(onboardingStepPath("vault")).toBe("/vault-setup")
		expect(onboardingStepPath("invite")).toBe("/onboarding/invite")
		expect(onboardingStepPath("org")).toBe("/onboarding/org")
		expect(onboardingStepPath("project")).toBe("/onboarding/project")
		expect(onboardingStepPath("import")).toBe("/onboarding/import")
		expect(onboardingStepPath("done")).toBe("/")
		expect(onboardingStepPath("unknown")).toBe("/")
	})
})
