import { zodResolver } from "@hookform/resolvers/zod";
import { CircleAlert, MessageSquare } from "lucide-react";
import { useEffect, useId, useState } from "react";
import { useForm } from "react-hook-form";
import { useLocation } from "react-router";
import { toast } from "sonner";
import { z } from "zod";
import { Button, type ButtonProps } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Field } from "@/components/ui/field";
import { Skeleton } from "@/components/ui/skeleton";
import { useFeedbackChannel, useSendFeedback } from "../hooks/use-feedback";

/** The longest message the control plane emails, in characters. */
const maxMessage = 5000;

const schema = z.object({
  message: z
    .string()
    .trim()
    .min(1, "Write a message before you send it.")
    .max(maxMessage, `Keep the message under ${maxMessage} characters.`),
});

type FeedbackValues = z.infer<typeof schema>;

type SendFeedbackButtonProps = Pick<ButtonProps, "variant" | "size" | "className"> & {
  /** Icon only, for the collapsed sidebar. The name stays for assistive tech. */
  compact?: boolean;
};

/**
 * Questions and feedback for the PDS team, from any page. The control plane
 * emails the message with the person as Reply-To; where it cannot send, the
 * dialog offers the address to write to instead. Until it has said which, the
 * dialog shows a placeholder rather than a form it may take away.
 */
export function SendFeedbackButton({
  variant = "outline",
  size,
  className,
  compact = false,
}: SendFeedbackButtonProps) {
  const [open, setOpen] = useState(false);

  return (
    <>
      <Button
        type="button"
        variant={variant}
        size={compact ? "icon" : size}
        className={className}
        aria-label={compact ? "Send feedback" : undefined}
        title={compact ? "Send feedback" : undefined}
        onClick={() => setOpen(true)}
      >
        <MessageSquare strokeWidth={1.5} aria-hidden="true" />
        {compact ? null : "Send feedback"}
      </Button>
      <SendFeedbackDialog open={open} onOpenChange={setOpen} />
    </>
  );
}

function SendFeedbackDialog({
  open,
  onOpenChange,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const channel = useFeedbackChannel(open);

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-w-lg">
        <DialogHeader>
          <DialogTitle>Send feedback</DialogTitle>
          <DialogDescription>
            A question, an idea, or something that got in your way.
          </DialogDescription>
        </DialogHeader>

        {channel.isPending ? (
          <Skeleton className="h-48 w-full rounded-md" />
        ) : channel.data?.available === false ? (
          <WriteToUs address={channel.data.address} onClose={() => onOpenChange(false)} />
        ) : (
          <FeedbackForm open={open} onDone={() => onOpenChange(false)} />
        )}
      </DialogContent>
    </Dialog>
  );
}

function FeedbackForm({ open, onDone }: { open: boolean; onDone: () => void }) {
  const fieldId = useId();
  const { pathname } = useLocation();
  const send = useSendFeedback();
  const {
    register,
    handleSubmit,
    reset,
    watch,
    formState: { errors },
  } = useForm<FeedbackValues>({
    resolver: zodResolver(schema),
    mode: "onBlur",
    defaultValues: { message: "" },
  });
  // Errors wait for blur, but Send follows every keystroke.
  const sendable = schema.safeParse({ message: watch("message") }).success;

  // Each opening starts a new message and forgets how the last send went.
  const resetSend = send.reset;
  useEffect(() => {
    if (open) {
      reset({ message: "" });
      resetSend();
    }
  }, [open, reset, resetSend]);

  return (
    <form
      className="space-y-4"
      noValidate
      onSubmit={handleSubmit((values) => {
        send.mutate(
          { message: values.message, page: pathname },
          {
            onSuccess: () => {
              toast.success("Feedback sent");
              onDone();
            },
          },
        );
      })}
    >
      <Field
        id={`${fieldId}-message`}
        label="Message"
        help="The PDS team reads every message and replies to the email on your account, if it has one."
        error={errors.message?.message}
      >
        {(field) => (
          <textarea
            {...field}
            {...register("message")}
            rows={7}
            disabled={send.isPending}
            className="w-full rounded-md border border-input bg-background px-3 py-2 text-sm text-foreground focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
          />
        )}
      </Field>

      {send.error ? (
        <div
          role="alert"
          className="flex items-start gap-2 rounded-lg border border-destructive px-4 py-3 text-sm"
        >
          <CircleAlert
            className="mt-0.5 size-4 shrink-0 text-destructive"
            strokeWidth={1.5}
            aria-hidden="true"
          />
          <span>{send.error.message} Your message is still here.</span>
        </div>
      ) : null}

      <DialogFooter>
        <Button type="button" variant="outline" disabled={send.isPending} onClick={onDone}>
          Close
        </Button>
        <Button type="submit" disabled={!sendable} loading={send.isPending}>
          {send.isPending ? "Sending..." : "Send"}
        </Button>
      </DialogFooter>
    </form>
  );
}

/** What a control plane that cannot send email shows: the address to write to. */
function WriteToUs({ address, onClose }: { address: string; onClose: () => void }) {
  return (
    <div className="space-y-4">
      <p className="text-sm">
        Email{" "}
        <a
          href={`mailto:${address}`}
          className="font-medium text-primary hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
        >
          {address}
        </a>{" "}
        with questions or feedback. The PDS team reads every message.
      </p>
      <DialogFooter>
        <Button type="button" onClick={onClose}>
          Close
        </Button>
      </DialogFooter>
    </div>
  );
}
