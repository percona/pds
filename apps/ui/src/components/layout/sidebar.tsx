import {
  Bell,
  Bot,
  Building2,
  ChevronDown,
  ChevronRight,
  CircleAlert,
  House,
  LifeBuoy,
  PanelLeftClose,
  Plug,
  PanelLeftOpen,
  ScrollText,
  Server,
  Settings,
  UserPlus,
  Users,
  X,
} from "lucide-react";
import type { LucideIcon } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import type { CSSProperties, ReactNode, RefObject } from "react";
import { Link, NavLink, useLocation } from "react-router";
import { TechnicalPreviewNotice } from "@/components/layout/technical-preview-notice";
import { useSidebarPreference } from "@/components/layout/sidebar-preference";
import { ThemeToggle } from "@/components/layout/theme-toggle";
import { OrganizationSwitcher, SignedInAs, useIsAdmin } from "@/features/auth";
import { useActivityAvailability } from "@/features/activity";
import { useAlerts } from "@/features/alerts";
import { SendFeedbackButton } from "@/features/feedback";
import { useFeature } from "@/features/flags";
import { TeamSelector } from "@/features/teams";
import { shortenedProductName } from "@/lib/product";
import { cn } from "@/lib/utils";
import { assetUrl } from "@/lib/base-path";
import { buttonVariants } from "@/components/ui/button";

type NavItem = {
  to: string;
  label: string;
  icon: LucideIcon;
};

const homeItem: NavItem = { to: "/", label: "Home", icon: House };
const environmentsItem: NavItem = { to: "/environments", label: "Environments", icon: Server };
const alertsItem: NavItem = { to: "/alerts", label: "Alerts", icon: Bell };
const activityItem: NavItem = { to: "/activity", label: "Activity", icon: ScrollText };
const supportItem: NavItem = { to: "/support", label: "Support", icon: LifeBuoy };
const agentsItem: NavItem = { to: "/agents", label: "AI agents", icon: Bot };
const connectorsItem: NavItem = { to: "/connectors", label: "Connectors", icon: Plug };
const teamsItem: NavItem = { to: "/teams", label: "Teams", icon: Users };
const usersItem: NavItem = { to: "/users", label: "Users", icon: UserPlus };
const settingsItem: NavItem = { to: "/settings", label: "Settings", icon: Settings };

const organizationItems = [teamsItem, usersItem, settingsItem];

const navClassName = ({ isActive }: { isActive: boolean }) =>
  cn(
    "group relative flex items-center gap-2 rounded-md px-2.5 py-2 text-sm font-medium",
    isActive
      ? "bg-accent text-foreground"
      : "text-muted-foreground hover:bg-accent hover:text-foreground",
  );

// The rail's nav scrolls, and a scrolling box clips anything absolutely
// positioned inside it, so a tooltip is placed against the viewport from the
// rect of the entry it names instead.
const tooltipClassName =
  "pointer-events-none fixed z-50 -translate-y-1/2 rounded-md border border-border bg-popover px-2 py-1 text-xs whitespace-nowrap text-popover-foreground";

type RailTipHandlers = {
  onMouseEnter: (event: { currentTarget: HTMLElement }) => void;
  onMouseLeave: () => void;
  onFocus: (event: { currentTarget: HTMLElement }) => void;
  onBlur: () => void;
};

function useRailTip(): { style: CSSProperties | null; handlers: RailTipHandlers } {
  const [style, setStyle] = useState<CSSProperties | null>(null);

  function show(event: { currentTarget: HTMLElement }) {
    const rect = event.currentTarget.getBoundingClientRect();
    setStyle({ top: rect.top + rect.height / 2, left: rect.right + 8 });
  }

  function hide() {
    setStyle(null);
  }

  return {
    style,
    handlers: { onMouseEnter: show, onMouseLeave: hide, onFocus: show, onBlur: hide },
  };
}

function RailTip({ label, style }: { label: string; style: CSSProperties | null }) {
  return (
    <span
      role="tooltip"
      aria-hidden="true"
      className={tooltipClassName}
      hidden={!style}
      style={style ?? undefined}
    >
      {label}
    </span>
  );
}

const organizationPaths = organizationItems.map((item) => item.to);

function inOrganization(pathname: string) {
  return organizationPaths.some((path) => pathname === path || pathname.startsWith(`${path}/`));
}

export function Sidebar({
  restoreFocusRef,
}: {
  restoreFocusRef?: RefObject<HTMLButtonElement | null>;
}) {
  // An environment built without the activity ring returns 501, so the entry is left
  // out rather than navigating to a page that cannot load.
  const activity = useActivityAvailability();
  // A surface that is turned off has no page to reach, so it has no entry.
  // The count is the firing criticals the control plane reports. While the read
  // is pending or has failed there is no number, and no number is not zero.
  const criticals = useAlerts().data?.criticals ?? 0;
  const environmentsOn = useFeature("clusters");
  const activityOn = useFeature("activity");
  const supportOn = useFeature("support");
  const mcpOn = useFeature("mcp");
  const connectionsOn = useFeature("connections");
  const admin = useIsAdmin();
  const { rail, phone, closeDrawer } = useSidebarPreference();
  const sidebarRef = useRef<HTMLDivElement>(null);
  const closeRef = useRef<HTMLButtonElement>(null);

  const items = [
    homeItem,
    ...(environmentsOn ? [environmentsItem] : []),
    alertsItem,
    ...(mcpOn ? [agentsItem] : []),
    ...(activityOn && activity.connected && !activity.checking ? [activityItem] : []),
    ...(connectionsOn ? [connectorsItem] : []),
    // Support without ServiceNow still has a page: it says so and points at Connectors.
    ...(supportOn ? [supportItem] : []),
  ];

  useEffect(() => {
    if (!phone) {
      return;
    }

    closeRef.current?.focus();
    const root = sidebarRef.current;

    function onKeyDown(event: KeyboardEvent) {
      if (event.key === "Escape") {
        if (event.defaultPrevented) {
          return;
        }
        event.preventDefault();
        closeDrawer();
        restoreFocusRef?.current?.focus();

        return;
      }
      if (event.key !== "Tab" || !root) {
        return;
      }

      const focusable = [...root.querySelectorAll<HTMLElement>("a[href], button:not([disabled])")];
      const first = focusable[0];
      const last = focusable[focusable.length - 1];
      if (!first || !last) {
        return;
      }
      if (event.shiftKey && document.activeElement === first) {
        event.preventDefault();
        last.focus();
      } else if (!event.shiftKey && document.activeElement === last) {
        event.preventDefault();
        first.focus();
      }
    }

    document.addEventListener("keydown", onKeyDown);

    return () => document.removeEventListener("keydown", onKeyDown);
  }, [phone, closeDrawer, restoreFocusRef]);

  function leave() {
    if (phone) {
      closeDrawer();
    }
  }

  return (
    <div
      ref={sidebarRef}
      id="app-sidebar"
      data-testid="sidebar"
      className={cn(
        "fixed inset-y-0 left-0 z-50 flex flex-col border-r border-border bg-card",
        rail ? "w-16" : "w-64",
      )}
    >
      <SidebarHeader rail={rail} phone={phone} closeRef={closeRef} onClose={closeDrawer} />

      <div className={cn(rail ? "px-1" : "px-2 pb-2")}>
        <OrganizationSwitcher compact={rail} />
        <TeamSelector compact={rail} />
      </div>

      <nav aria-label="Main" className="flex-1 space-y-1 overflow-y-auto px-2 py-2">
        {items.map((item) => (
          <NavEntry
            key={item.to}
            item={item}
            rail={rail}
            onNavigate={leave}
            badge={
              item.to === alertsItem.to && criticals > 0 ? (
                <CriticalCount count={criticals} rail={rail} />
              ) : null
            }
          />
        ))}
        {admin ? <OrganizationNav rail={rail} onNavigate={leave} /> : null}
      </nav>

      <div className={cn("border-t border-border", rail ? "p-2" : "px-2 py-2")}>
        <SendFeedbackButton
          variant="ghost"
          size="sm"
          compact={rail}
          className={cn("w-full", rail ? undefined : "justify-start")}
        />
      </div>

      <SignedInAs compact={rail} />
    </div>
  );
}

function SidebarHeader({
  rail,
  phone,
  closeRef,
  onClose,
}: {
  rail: boolean;
  phone: boolean;
  closeRef: RefObject<HTMLButtonElement | null>;
  onClose: () => void;
}) {
  const { toggleCollapsed } = useSidebarPreference();

  const collapse = phone ? null : (
    <button
      type="button"
      className={cn(buttonVariants({ variant: "ghost", size: "icon" }), "size-7")}
      aria-expanded={!rail}
      aria-label={rail ? "Expand sidebar" : "Collapse sidebar"}
      onClick={toggleCollapsed}
    >
      {rail ? (
        <PanelLeftOpen strokeWidth={1.5} aria-hidden="true" />
      ) : (
        <PanelLeftClose strokeWidth={1.5} aria-hidden="true" />
      )}
    </button>
  );

  return (
    <div
      className={cn(
        "flex gap-1 px-2 py-2",
        rail ? "flex-col items-center" : "min-h-14 items-center justify-between px-3",
      )}
    >
      {phone ? (
        <button
          ref={closeRef}
          type="button"
          className={buttonVariants({ variant: "ghost", size: "icon" })}
          aria-label="Close menu"
          onClick={onClose}
        >
          <X strokeWidth={1.5} aria-hidden="true" />
        </button>
      ) : null}
      <ProductHome rail={rail} />
      {rail || phone ? (
        <ThemeToggle className="size-7" />
      ) : (
        <div className="flex shrink-0 items-center">
          <ThemeToggle className="size-7 shrink-0" />
          <span className="-mr-1">{collapse}</span>
        </div>
      )}
      {rail ? collapse : null}
    </div>
  );
}

function ProductHome({ rail }: { rail: boolean }) {
  const tip = useRailTip();

  return (
    <div className={cn("flex min-w-0 flex-col", rail ? "items-center gap-1.5" : "items-start")}>
      <Link
        to="/"
        className="relative flex min-w-0 items-center gap-2 rounded-md"
        {...(rail ? tip.handlers : {})}
      >
        <img src={assetUrl("percona-mark.svg")} alt="" className="size-5 shrink-0" />
        <span
          className={cn(
            "whitespace-nowrap text-sm font-semibold leading-tight tracking-tight",
            rail && "sr-only",
          )}
        >
          {shortenedProductName}
        </span>
        {rail ? <RailTip label={shortenedProductName} style={tip.style} /> : null}
      </Link>
      {/* Indented by the logo and its gap, so the label lines up under the name. */}
      <div className={cn("flex", !rail && "pl-7")}>
        <TechnicalPreviewNotice compact={rail} />
      </div>
    </div>
  );
}

function NavEntry({
  item,
  rail,
  badge,
  onNavigate,
}: {
  item: NavItem;
  rail: boolean;
  badge: ReactNode;
  onNavigate: () => void;
}) {
  const Icon = item.icon;
  const tip = useRailTip();
  // A database page lives under its environment, though its route does not.
  const { pathname } = useLocation();
  const underEnvironment = item.to === environmentsItem.to && pathname.startsWith("/databases/");

  return (
    <NavLink
      to={item.to}
      end={item.to === homeItem.to}
      onClick={onNavigate}
      aria-current={underEnvironment ? "page" : undefined}
      className={({ isActive }) =>
        cn(navClassName({ isActive: isActive || underEnvironment }), rail && "justify-center px-0")
      }
      {...(rail ? tip.handlers : {})}
    >
      <Icon className="size-4 shrink-0" strokeWidth={1.5} aria-hidden="true" />
      <span className={rail ? "sr-only" : undefined}>{item.label}</span>
      {badge}
      {rail ? <RailTip label={item.label} style={tip.style} /> : null}
    </NavLink>
  );
}

function OrganizationNav({ rail, onNavigate }: { rail: boolean; onNavigate: () => void }) {
  const current = inOrganization(useLocation().pathname);
  // Null until the person opens or closes the group themselves. Until then
  // the expanded sidebar shows it open on one of its pages, so the current
  // page is never hidden in a closed group.
  const [choice, setChoice] = useState<boolean | null>(null);
  const open = choice ?? (!rail && current);
  const rootRef = useRef<HTMLDivElement>(null);
  const tip = useRailTip();

  // The rail's menu is a popover: closing it hands the group back to the
  // default, so expanding the sidebar later still opens it on its own page.
  function close() {
    setChoice(rail ? null : false);
  }

  useEffect(() => {
    if (!open || !rail) {
      return;
    }

    function onPointerDown(event: MouseEvent) {
      if (!rootRef.current?.contains(event.target as Node)) {
        setChoice(null);
      }
    }

    document.addEventListener("mousedown", onPointerDown);

    return () => document.removeEventListener("mousedown", onPointerDown);
  }, [open, rail]);

  return (
    <div ref={rootRef} className={cn("relative", rail ? "mt-2 border-t border-border pt-2" : "")}>
      <button
        type="button"
        className={cn(
          navClassName({ isActive: current && !open }),
          "w-full",
          rail && "justify-center px-0",
        )}
        aria-expanded={open}
        aria-controls="sidebar-organization"
        onClick={() => setChoice(!open)}
        {...(rail ? tip.handlers : {})}
      >
        <Building2 className="size-4 shrink-0" strokeWidth={1.5} aria-hidden="true" />
        <span className={cn(rail ? "sr-only" : "flex-1 text-left")}>Organization</span>
        {rail ? null : open ? (
          <ChevronDown className="size-4 shrink-0" strokeWidth={1.5} aria-hidden="true" />
        ) : (
          <ChevronRight className="size-4 shrink-0" strokeWidth={1.5} aria-hidden="true" />
        )}
        {rail && !open ? <RailTip label="Organization" style={tip.style} /> : null}
      </button>
      {open ? (
        <div
          id="sidebar-organization"
          role="group"
          aria-label="Organization"
          className={cn(
            rail
              ? "absolute bottom-0 left-full z-50 ml-2 w-48 rounded-lg border border-border bg-popover p-1 shadow-lg"
              : "space-y-1 pt-1",
          )}
          onKeyDown={(event) => {
            if (event.key !== "Escape") {
              return;
            }
            event.preventDefault();
            event.stopPropagation();
            close();
          }}
        >
          {rail ? (
            <p className="px-2.5 pt-1.5 pb-1 text-xs font-medium text-muted-foreground">
              Organization
            </p>
          ) : null}
          {organizationItems.map((item) => (
            <NavEntry
              key={item.to}
              item={item}
              rail={false}
              badge={null}
              onNavigate={() => {
                if (rail) {
                  close();
                }
                onNavigate();
              }}
            />
          ))}
        </div>
      ) : null}
    </div>
  );
}

function CriticalCount({ count, rail }: { count: number; rail: boolean }) {
  const words = count === 1 ? "1 critical alert firing" : `${count} critical alerts firing`;

  if (rail) {
    return (
      <span className="absolute -top-1 -right-1 flex h-4 min-w-4 items-center justify-center rounded-full bg-destructive px-1 text-xs font-medium text-destructive-foreground">
        <span className="font-mono" aria-hidden="true">
          {count}
        </span>
        <span className="sr-only">{words}</span>
      </span>
    );
  }

  return (
    <span className="ml-auto flex items-center gap-1 text-xs font-medium text-destructive">
      <CircleAlert className="size-3.5" strokeWidth={1.5} aria-hidden="true" />
      <span className="font-mono" aria-hidden="true">
        {count}
      </span>
      <span className="sr-only">{words}</span>
    </span>
  );
}
