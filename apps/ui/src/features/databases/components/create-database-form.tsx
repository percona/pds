import { zodResolver } from "@hookform/resolvers/zod";
import { ChevronDown, ChevronRight, CircleAlert, TriangleAlert } from "lucide-react";
import { useId, useState } from "react";
import { Controller, useForm } from "react-hook-form";
import { Link } from "react-router";
import { z } from "zod";
import { Button } from "@/components/ui/button";
import { Field } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import type { EnvironmentCapacity } from "@/features/environments";
import { ProfilePicker, defaultProfileId, findProfile, resourceBounds } from "@/features/profiles";
import { ContactSupportDialog, publicSupportPortalUrl } from "@/features/support";
import { productName } from "@/lib/product";
import { cn } from "@/lib/utils";
import { allowsAnyAddress, defaultSourceRange, parseSourceRanges } from "../access";
import { createNameLimits, engineChoicePhrase, engines, visibleEngines } from "../engines";
import type { CreateDatabaseInput, DatabaseAccessChoice, DatabaseEngine } from "../types";
import { DatabaseCostEstimate } from "./database-cost-estimate";
import { DatabaseFitWarning } from "./database-fit-warning";
import { EngineIcon } from "./engine-icon";

// A DNS-1035 label: the engine names a Kubernetes Service after the database,
// and a Service name must start with a letter. The adapter checks it again;
// this only saves a round trip.
const databaseName = /^[a-z]([-a-z0-9]*[a-z0-9])?$/;

const databaseNameMessage =
  "Use lowercase letters, numbers, and dashes. Start with a letter and end with a letter or number.";

/**
 * Where the form can put a database. Cluster is a create that sends no
 * access, which only MongoDB offers: the other engines always get a load
 * balancer.
 */
type AccessChoice = "cluster" | DatabaseAccessChoice;

const loadBalancerChoices: ReadonlyArray<{ value: AccessChoice; label: string }> = [
  { value: "private", label: "Private" },
  { value: "public", label: "Public" },
];

const mongodbAccessChoices: ReadonlyArray<{ value: AccessChoice; label: string }> = [
  { value: "cluster", label: "Kubernetes cluster" },
  ...loadBalancerChoices,
];

function accessChoicesFor(
  engine: DatabaseEngine,
): ReadonlyArray<{ value: AccessChoice; label: string }> {
  return engine === "mongodb" ? mongodbAccessChoices : loadBalancerChoices;
}

const schema = z
  .object({
    engine: z.enum(["mysql", "postgresql", "mongodb"]),
    profile: z.enum(["dev", "staging", "prod"]),
    name: z
      .string()
      .trim()
      .min(1, "Enter a name.")
      .max(63, "Use 63 characters or fewer.")
      .regex(databaseName, databaseNameMessage),
    cpu: boundedInteger("CPU", "cores", resourceBounds.cpu.min, resourceBounds.cpu.max),
    memory: boundedInteger("Memory", "GB", resourceBounds.memory.min, resourceBounds.memory.max),
    storage: boundedInteger(
      "Storage",
      "GB",
      resourceBounds.storage.min,
      resourceBounds.storage.max,
    ),
    access: z.enum(["cluster", "private", "public"]),
    sourceRanges: z.string(),
  })
  .superRefine((values, ctx) => {
    const nameLimit = createNameLimits[values.engine];
    if (nameLimit && values.name.length > nameLimit.limit) {
      ctx.addIssue({
        code: "custom",
        path: ["name"],
        message: `Use ${nameLimit.limit} characters or fewer for ${nameLimit.label}. ${nameLimit.reason}`,
      });
    }
    if (values.access !== "public") {
      return;
    }

    const parsed = parseSourceRanges(values.sourceRanges);
    const error =
      parsed.error ??
      (parsed.ranges.length === 0 ? "Enter at least one address or range." : undefined);
    if (error) {
      ctx.addIssue({ code: "custom", path: ["sourceRanges"], message: error });
    }
  });

type CreateDatabaseFormValues = z.infer<typeof schema>;

// The limit is stated before anything is typed, so a shorter engine limit is
// not first learned from an error.
function nameLimitHelp(engine: DatabaseEngine): string {
  const limit = createNameLimits[engine];

  return limit ? `Up to ${limit.limit} characters for ${limit.label}.` : "Up to 63 characters.";
}

// Overrides arrive as text. An empty field means "keep the profile value", so
// it passes; anything else has to be a whole number inside the bounds.
function boundedInteger(field: string, unit: string, min: number, max: number) {
  const message = `${field} must be between ${min} and ${max} ${unit}.`;

  return z
    .string()
    .trim()
    .refine((value) => {
      if (value === "") {
        return true;
      }

      const parsed = Number(value);

      return Number.isInteger(parsed) && parsed >= min && parsed <= max;
    }, message);
}

// An override that is a whole number inside its bounds. A half-typed or
// out-of-bounds value is the schema's to report, not the estimate's or the fit
// warning's to guess at.
function validOverride(override: string, bounds: { min: number; max: number }): number | undefined {
  const parsed = Number(override.trim());
  const valid =
    override.trim() !== "" &&
    Number.isInteger(parsed) &&
    parsed >= bounds.min &&
    parsed <= bounds.max;

  return valid ? parsed : undefined;
}

type CreateDatabaseFormProps = {
  onSubmit: (input: CreateDatabaseInput) => void;
  submitting?: boolean;
  error?: string | null;
  /**
   * False when the adapter answered 501. The dialog still opens so the
   * pre-filled text can be copied to the public portal.
   */
  supportConnected?: boolean;
  supportPortalUrl?: string;
  /** The environment this database is created on. */
  environment: string;
  /** The AWS region the environment runs in, when it is known. The estimate needs it. */
  region?: string;
  /** What the environment's nodes last reported. Without it the fit is not checked. */
  capacity?: EnvironmentCapacity;
};

/**
 * The create form: engine when more than one is offered, then profile, then
 * the one required field, then the overrides most creates never touch.
 *
 * The overrides are CPU, memory, and storage. There is no namespace field: the
 * adapter manages exactly one namespace and rejects any other value, and the
 * browser has no way to know which one it is.
 */
export function CreateDatabaseForm({
  onSubmit,
  submitting,
  error,
  supportConnected = true,
  supportPortalUrl = publicSupportPortalUrl,
  environment,
  region,
  capacity,
}: CreateDatabaseFormProps) {
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const [supportOpen, setSupportOpen] = useState(false);
  const advancedId = useId();

  const {
    control,
    formState: { errors, isValid },
    getFieldState,
    getValues,
    handleSubmit,
    register,
    setValue,
    trigger,
    watch,
  } = useForm<CreateDatabaseFormValues>({
    resolver: zodResolver(schema),
    // onTouched shows an error only after a field has been left, and still
    // recomputes isValid on every keystroke so the submit button unlocks as
    // soon as the form is usable.
    mode: "onTouched",
    defaultValues: {
      engine: "mysql",
      profile: defaultProfileId,
      name: "",
      cpu: "",
      memory: "",
      storage: "",
      access: "private",
      sourceRanges: "",
    },
  });

  const engine = watch("engine");
  const profileId = watch("profile");
  const name = watch("name");
  const access = watch("access");
  const sourceRanges = watch("sourceRanges");
  const storageOverride = watch("storage");
  const cpuOverride = watch("cpu");
  const memoryOverride = watch("memory");
  const profile = findProfile(profileId);
  const accessId = useId();
  const parsedRanges = parseSourceRanges(sourceRanges).ranges;
  const storageGb = validOverride(storageOverride, resourceBounds.storage) ?? profile.storageGb;
  const openToAnyAddress = access === "public" && allowsAnyAddress(parsedRanges);

  return (
    <>
      <form
        className="space-y-8"
        noValidate
        onSubmit={handleSubmit((values) => onSubmit(toCreateInput(values, environment)))}
      >
        {visibleEngines.length > 1 ? (
          <fieldset className="space-y-3">
            <legend className="text-base font-semibold">Engine</legend>
            <p className="text-sm text-muted-foreground">
              {productName} can run any of these engines. Match the one your application already
              uses.
            </p>
            <Controller
              control={control}
              name="engine"
              render={({ field }) => (
                <EnginePicker
                  value={field.value}
                  onChange={(next) => {
                    field.onChange(next);
                    // Only MongoDB starts inside the Kubernetes cluster, because
                    // each of its members would get a load balancer. The other
                    // engines always have one, private unless asked.
                    const choices = accessChoicesFor(next);
                    if (next === "mongodb") {
                      setValue("access", "cluster", { shouldValidate: true });
                    } else if (!choices.some((choice) => choice.value === getValues("access"))) {
                      setValue("access", "private", { shouldValidate: true });
                    }
                    // The name's length limit depends on the engine, and
                    // onTouched only checks a field again when that field
                    // changes. A name the user has left is checked against the
                    // new engine; an untouched one still waits for its blur.
                    if (getFieldState("name").isTouched) {
                      void trigger("name");
                    }
                  }}
                  disabled={submitting}
                />
              )}
            />
            <p className="text-sm text-muted-foreground">
              Not sure which to pick?{" "}
              <button
                type="button"
                disabled={submitting}
                onClick={() => setSupportOpen(true)}
                className="rounded-md font-medium text-primary hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
              >
                Contact support
              </button>
            </p>
          </fieldset>
        ) : null}

        <fieldset className="space-y-3">
          <legend className="text-base font-semibold">Profile</legend>
          <Controller
            control={control}
            name="profile"
            render={({ field }) => (
              <ProfilePicker value={field.value} onChange={field.onChange} disabled={submitting} />
            )}
          />
        </fieldset>

        <Field
          id="database-name"
          label="Name"
          help={`Apps resolve this as the hostname. It cannot be changed later. ${nameLimitHelp(engine)}`}
          error={errors.name?.message}
        >
          {(props) => (
            <Input {...register("name")} {...props} autoComplete="off" disabled={submitting} />
          )}
        </Field>

        <fieldset className="space-y-3">
          <legend id={`${accessId}-legend`} className="text-base font-semibold">
            Access
          </legend>
          <div className="space-y-1.5">
            <div
              role="radiogroup"
              aria-labelledby={`${accessId}-legend`}
              aria-describedby={`${accessId}-help ${accessId}-choice`}
              className="inline-flex gap-1 rounded-md border border-input bg-muted p-0.5"
            >
              {accessChoicesFor(engine).map((choice) => (
                <label
                  key={choice.value}
                  className={cn(
                    "cursor-pointer rounded-md px-4 py-1.5 text-sm font-medium text-muted-foreground transition-colors",
                    "has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-offset-2 has-[:focus-visible]:outline-primary",
                    "has-[:checked]:bg-primary has-[:checked]:text-primary-foreground",
                    submitting && "cursor-not-allowed opacity-50",
                  )}
                >
                  <input
                    type="radio"
                    value={choice.value}
                    {...register("access", {
                      onChange: (event) => {
                        if (event.target.value === "public" && sourceRanges.trim() === "") {
                          setValue("sourceRanges", defaultSourceRange, {
                            shouldDirty: true,
                            shouldValidate: true,
                          });
                        }
                      },
                    })}
                    disabled={submitting}
                    className="sr-only"
                  />
                  {choice.label}
                </label>
              ))}
            </div>
            <p id={`${accessId}-choice`} className="text-sm">
              {accessSentence(access)}
            </p>
            <p id={`${accessId}-help`} className="text-sm text-muted-foreground">
              {loadBalancerSentence(engine, access, profile.members)}
            </p>
            {engine === "mongodb" && access !== "cluster" ? (
              <p className="text-sm text-muted-foreground">
                From outside the Kubernetes cluster, a client reaches one member at a time: it
                writes only while that member is the primary and does not follow a failover.
              </p>
            ) : null}
          </div>

          {access === "public" ? (
            <div className="space-y-3">
              <Field
                id="database-source-ranges"
                label="Allowed addresses"
                help="IP addresses or CIDR ranges, separated by commas. 0.0.0.0/0 allows any address."
                error={errors.sourceRanges?.message}
              >
                {(props) => (
                  <Input
                    {...register("sourceRanges")}
                    {...props}
                    autoComplete="off"
                    spellCheck={false}
                    className="font-mono"
                    disabled={submitting}
                  />
                )}
              </Field>

              {openToAnyAddress ? (
                <p className="flex items-start gap-2 text-sm">
                  <TriangleAlert
                    className="mt-0.5 size-4 shrink-0 text-warning"
                    strokeWidth={1.5}
                    aria-hidden="true"
                  />
                  <span>
                    Any address on the internet can connect. Replace 0.0.0.0/0 to limit who can.
                  </span>
                </p>
              ) : null}
            </div>
          ) : null}
        </fieldset>

        <div className="space-y-4">
          <button
            type="button"
            aria-expanded={advancedOpen}
            aria-controls={advancedId}
            onClick={() => setAdvancedOpen((open) => !open)}
            className="flex items-center gap-1.5 rounded-md text-sm font-medium text-foreground"
          >
            {advancedOpen ? (
              <ChevronDown className="size-4" strokeWidth={1.5} aria-hidden="true" />
            ) : (
              <ChevronRight className="size-4" strokeWidth={1.5} aria-hidden="true" />
            )}
            Advanced
          </button>

          {advancedOpen ? (
            <div id={advancedId} className="grid gap-6 sm:grid-cols-2">
              <Field
                id="database-cpu"
                label="CPU cores"
                help={`${profile.label} uses ${profile.cpuCores === 1 ? "1 core" : `${profile.cpuCores} cores`}. Allowed ${resourceBounds.cpu.min} to ${resourceBounds.cpu.max}.`}
                error={errors.cpu?.message}
              >
                {(props) => (
                  <Input
                    {...register("cpu")}
                    {...props}
                    inputMode="numeric"
                    className="font-mono"
                    disabled={submitting}
                  />
                )}
              </Field>

              <Field
                id="database-memory"
                label="Memory in GB"
                help={`${profile.label} uses ${profile.memoryGb} GB. Allowed ${resourceBounds.memory.min} to ${resourceBounds.memory.max}.`}
                error={errors.memory?.message}
              >
                {(props) => (
                  <Input
                    {...register("memory")}
                    {...props}
                    inputMode="numeric"
                    className="font-mono"
                    disabled={submitting}
                  />
                )}
              </Field>

              <Field
                id="database-storage"
                label="Storage in GB"
                help={`${profile.label} uses ${profile.storageGb} GB. Allowed ${resourceBounds.storage.min} to ${resourceBounds.storage.max}.`}
                error={errors.storage?.message}
              >
                {(props) => (
                  <Input
                    {...register("storage")}
                    {...props}
                    inputMode="numeric"
                    className="font-mono"
                    disabled={submitting}
                  />
                )}
              </Field>
            </div>
          ) : null}
        </div>

        <DatabaseFitWarning
          capacity={capacity}
          engine={engine}
          profile={profileId}
          cpuCores={validOverride(cpuOverride, resourceBounds.cpu)}
          memoryGb={validOverride(memoryOverride, resourceBounds.memory)}
        />

        <DatabaseCostEstimate
          engine={engine}
          members={profile.members}
          storageGb={storageGb}
          access={access}
          region={region}
        />

        {error ? (
          <div
            role="alert"
            className="flex items-start gap-2 rounded-lg border border-destructive px-4 py-3 text-sm"
          >
            <CircleAlert
              className="mt-0.5 size-4 shrink-0 text-destructive"
              strokeWidth={1.5}
              aria-hidden="true"
            />
            <span>{error}</span>
          </div>
        ) : null}

        <div className="flex items-center gap-2">
          <Button type="submit" disabled={!isValid} loading={submitting}>
            {submitting ? "Creating..." : "Create database"}
          </Button>
          <Button variant="outline" asChild>
            <Link to={`/environments/${encodeURIComponent(environment)}`}>Cancel</Link>
          </Button>
        </div>
      </form>
      {visibleEngines.length > 1 ? (
        <ContactSupportDialog
          open={supportOpen}
          onOpenChange={setSupportOpen}
          subject="Help choosing a database engine"
          description={engineChoiceDescription({ engine, profile: profileId, name })}
          context={engineChoiceContext({ engine, profile: profileId, name })}
          connected={supportConnected}
          portalUrl={supportPortalUrl}
        />
      ) : null}
    </>
  );
}

// Only fields the developer actually set travel to the adapter: an empty
// override must not read as "zero cores".
function toCreateInput(values: CreateDatabaseFormValues, environment: string): CreateDatabaseInput {
  const input: CreateDatabaseInput = {
    name: values.name,
    engine: values.engine,
    profile: values.profile,
    environment,
  };

  if (values.cpu !== "") input.cpu = Number(values.cpu);
  if (values.memory !== "") input.memory = Number(values.memory);
  if (values.storage !== "") input.storage = Number(values.storage);

  if (values.access !== "cluster") {
    input.access = values.access;
    if (values.access === "public") {
      input.sourceRanges = parseSourceRanges(values.sourceRanges).ranges;
    }
  }

  return input;
}

function accessSentence(access: AccessChoice): string {
  switch (access) {
    case "cluster":
      return "Reachable only from inside the Kubernetes cluster.";
    case "public":
      return "Reachable from the internet.";
    default:
      return "Reachable from your VPC and the networks connected to it.";
  }
}

/**
 * What the choice costs. A MongoDB member is reached directly, so each one
 * gets its own load balancer and the count follows the profile's members.
 */
function loadBalancerSentence(
  engine: DatabaseEngine,
  access: AccessChoice,
  members: number,
): string {
  if (access === "cluster") {
    return "Apps outside the Kubernetes cluster cannot connect.";
  }
  if (engine === "mongodb") {
    return `Adds one load balancer per member, ${members} in all, in your cloud account, billed by your cloud provider.`;
  }

  return "Adds a load balancer in your cloud account, billed by your cloud provider.";
}

function engineChoiceDescription(values: {
  engine: DatabaseEngine;
  profile: CreateDatabaseFormValues["profile"];
  name: string;
}): string {
  const engine = engines.find((item) => item.id === values.engine)?.label ?? values.engine;
  const profile = findProfile(values.profile).label;
  const name = values.name.trim() === "" ? "not set yet" : values.name.trim();

  return [
    `I am creating a database in ${productName} and I am not sure whether to pick ${engineChoicePhrase}.`,
    "",
    "What I have so far:",
    `Engine selected: ${engine}`,
    `Profile: ${profile}`,
    `Name: ${name}`,
    "",
    "Please recommend an engine.",
  ].join("\n");
}

function engineChoiceContext(values: {
  engine: DatabaseEngine;
  profile: CreateDatabaseFormValues["profile"];
  name: string;
}) {
  const name = values.name.trim();

  return {
    engine: values.engine,
    profile: values.profile,
    ...(name === "" ? {} : { database: name }),
  };
}

type EnginePickerProps = {
  value: DatabaseEngine;
  onChange: (engine: DatabaseEngine) => void;
  disabled?: boolean;
};

function EnginePicker({ value, onChange, disabled }: EnginePickerProps) {
  const groupId = useId();

  return (
    <div className="grid gap-3 sm:grid-cols-2">
      {visibleEngines.map((engine) => {
        const inputId = `${groupId}-${engine.id}`;
        const labelId = `${inputId}-label`;
        const detailId = `${inputId}-detail`;
        const checked = engine.id === value;

        return (
          <label
            key={engine.id}
            htmlFor={inputId}
            data-testid={`engine-card-${engine.id}`}
            className={cn(
              "flex cursor-pointer flex-col gap-1 rounded-lg border bg-card p-4 transition-colors",
              "has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-offset-2 has-[:focus-visible]:outline-primary",
              checked ? "border-primary" : "border-border hover:bg-accent",
              disabled && "cursor-not-allowed opacity-50",
            )}
          >
            <input
              id={inputId}
              type="radio"
              name={groupId}
              value={engine.id}
              checked={checked}
              disabled={disabled}
              onChange={() => onChange(engine.id)}
              aria-labelledby={labelId}
              aria-describedby={detailId}
              className="sr-only"
            />
            <span className="flex items-center gap-2">
              <EngineIcon engine={engine.id} className="size-4" />
              <span id={labelId} className="text-sm font-medium">
                {engine.label}
              </span>
            </span>
            <span id={detailId} className="text-sm text-muted-foreground">
              {engine.detail}
            </span>
          </label>
        );
      })}
    </div>
  );
}
