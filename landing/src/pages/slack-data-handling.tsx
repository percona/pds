import { Article, ArticleSection } from "@/components/article";
import { textLink } from "@/lib/utils";

export function SlackDataHandlingPage() {
  return (
    <Article
      eyebrow="PDS for Slack"
      title="PDS for Slack: data handling"
      lead="PDS for Slack lets people in your organization ask the PDS Assistant about their databases in a Slack direct message, and sends alerts to a channel. This page says what happens to the text and data that passes through it."
    >
      <ArticleSection title="Which model reads your messages">
        <p>
          Your messages go to your own model provider and your own key, the one your organization
          admin set in the console. Percona does not provide a model for PDS for Slack, and your
          messages are not sent to any other provider. The key can be an Anthropic key or a Cursor
          key, and an organization with both is answered by Anthropic. Without a key, people cannot
          ask the Assistant questions in Slack, and alerts still arrive.
        </p>
        <p>
          With a Cursor key, each question runs on a Cursor cloud agent that PDS creates in your
          Cursor account for that question. PDS asks Cursor to delete the agent as soon as the
          answer is ready, so a failed deletion leaves an agent you can delete in Cursor. The answer
          arrives as one message, not a live-updating one.
        </p>
      </ArticleSection>

      <ArticleSection title="No training">
        <p>
          Slack messages, the answers to them and the data they touch are never used to train a
          model by PDS or Percona. Your provider's own terms govern what it does with the requests
          your key sends it.
        </p>
      </ArticleSection>

      <ArticleSection title="What PDS keeps, and for how long">
        <ul className="list-disc space-y-2 pl-5">
          <li>
            <strong>Conversations are kept for at most 24 hours</strong> after the person's last
            message, sealed with the control plane's encryption key. A self-hosted control plane has
            the same 24 hours, with no setting to change it.
          </li>
          <li>
            <strong>A conversation is deleted at once</strong> when the person unlinks their
            account, an admin disconnects the workspace, the app is uninstalled, or the person's
            Slack account is deleted.
          </li>
          <li>
            <strong>PDS never reads your Slack history.</strong> It sees only the messages people
            send to the app, and the channels you invite it to.
          </li>
          <li>
            <strong>Slack conversations stay out of the console Chat list.</strong> The Slack thread
            is the only record.
          </li>
          <li>
            <strong>Tokens and passwords are never in a message.</strong> Every message PDS sends to
            Slack passes a filter that removes credentials, and a database password is never
            available to a Slack conversation.
          </li>
        </ul>
      </ArticleSection>

      <ArticleSection title="Tenancy">
        <p>
          One Slack workspace connects to one organization, and an organization connects one Slack
          workspace. Each person links their own Slack account to their own PDS user, and acts with
          the access they chose when they linked it, never more than their role allows. Alerts for a
          team go only to the channel that team mapped. Enterprise Grid is not supported.
        </p>
      </ArticleSection>

      <ArticleSection title="Where it runs">
        <p>
          Your Slack data is handled in the region where the Percona-hosted control plane runs. A
          self-hosted control plane handles it wherever you run it.
        </p>
      </ArticleSection>

      <ArticleSection title="Related">
        <p>
          Read{" "}
          <a href="/byoc/" className={textLink}>
            bring your own cloud
          </a>{" "}
          for what runs where, and{" "}
          <a href="/ai-agents/" className={textLink}>
            AI agents
          </a>{" "}
          for the other ways an assistant can reach PDS.
        </p>
      </ArticleSection>
    </Article>
  );
}
