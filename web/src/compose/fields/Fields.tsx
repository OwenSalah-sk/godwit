import { RiArrowDownSLine } from "@remixicon/react";
import { type ReactNode, type Ref, useId, useImperativeHandle, useRef, useState } from "react";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { type PopupMenu, popupUnder, separator } from "@/components/wit-menu";
import type { Account, Alias, ContactHit, MenuEntry, SignatureChoice } from "@/mygo";
import type { T } from "@/shared/i18n";
import { AddressInput } from "./AddressInput";
import { commit, invalid } from "./address";

type AddressKey = "to" | "cc" | "bcc" | "replyTo";

/** A change to the header fields: only the fields that changed. */
export type FieldsEdit = Partial<{
  to: string[];
  cc: string[];
  bcc: string[];
  replyTo: string;
  subject: string;
}>;

/**
 * What the page needs: the settle hook makes typed-but-uncommitted addresses addresses; replaced
 * says the recipients were replaced by the draft as stored, so text still typed shows the clash.
 */
export interface FieldsHandle {
  commitPending(): void;
  replaced(): void;
}

const none: Record<AddressKey, string> = { to: "", cc: "", bcc: "", replyTo: "" };

/** What the From menu's SimpleLogin section says (ADR 0053): its heading, and its two last entries. */
export interface AliasLabels {
  header: string;
  other: string;
  create: string;
}

/** How many aliases used last the From menu lists; the others are found by "Other alias…". */
export const RECENT_ALIASES = 4;

/** Every SimpleLogin alias of the accounts once, with the accounts that can send from it. */
export function allAliases(accounts: Account[]): { alias: Alias; accounts: number[] }[] {
  const byID = new Map<number, { alias: Alias; accounts: number[] }>();
  for (const a of accounts) {
    for (const al of a.aliases ?? []) {
      const x = byID.get(al.id);
      if (x) x.accounts.push(a.id);
      else byID.set(al.id, { alias: al, accounts: [a.id] });
    }
  }
  return [...byID.values()];
}

/** The account a draft from alias goes through: from when it can send from it, else the first that can. */
export function aliasAccount(accounts: Account[], alias: number, from: number): number {
  const x = allAliases(accounts).find((y) => y.alias.id === alias);
  if (!x) return from;
  return x.accounts.includes(from) ? from : x.accounts[0];
}

/** The account a new alias forwards to: from when SimpleLogin knows its address, else the first it knows. */
export function newAliasAccount(accounts: Account[], from: number): number {
  if (accounts.find((a) => a.id === from)?.simpleLogin) return from;
  return accounts.find((a) => a.simpleLogin)?.id ?? 0;
}

function aliasLabel(al: Alias) {
  return al.name ? `${al.name} <${al.email}>` : al.email;
}

/**
 * The From menu's entries: each account's address, then its identities as "Name <address>". With
 * labels, a SimpleLogin section follows under its heading, kept short: the draft's alias, the
 * aliases used last (RECENT_ALIASES), "Other alias…" ("sl:other") for the rest and, when SimpleLogin
 * knows an account's address, "New SimpleLogin alias…" ("sl:new"). An alias is "sl:<id>".
 */
export function fromEntries(
  accounts: Account[],
  from: number,
  identity: number,
  alias = 0,
  labels?: AliasLabels,
  relay?: string,
): MenuEntry[] {
  const out: MenuEntry[] = [];
  // A reply through an Apple relay alias (ADR 0058): the alias first, checked ("ar:0"); picking
  // another From ends it, and nothing brings it back but a new reply.
  if (relay !== undefined)
    out.push({ id: "ar:0", label: relay, radio: true, checked: true }, separator);
  const own = alias === 0 && relay === undefined;
  for (const a of accounts) {
    const ids = a.identities ?? [];
    if (ids.length > 0 && out.length > 0 && !(relay !== undefined && out.length === 2))
      out.push(separator);
    out.push({
      id: `${a.id}:0`,
      label: a.email,
      radio: true,
      checked: own && a.id === from && identity === 0,
    });
    for (const i of ids) {
      out.push({
        id: `${a.id}:${i.id}`,
        label: i.name ? `${i.name} <${i.email}>` : i.email,
        radio: true,
        checked: own && a.id === from && i.id === identity,
      });
    }
    if (ids.length > 0) out.push(separator);
  }
  if (out.at(-1)?.separator) out.pop();
  if (!labels) return out;
  const all = allAliases(accounts);
  const creatable = accounts.some((a) => a.simpleLogin);
  if (all.length === 0 && !creatable) return out;
  if (out.length > 0) out.push(separator);
  out.push({ id: "sl:header", label: labels.header, header: true });
  const chosen = alias ? all.find((x) => x.alias.id === alias) : undefined;
  const shown = chosen ? [chosen] : [];
  const recent = all
    .filter((x) => x !== chosen && (x.alias.lastSent ?? 0) > 0)
    .sort((x, y) => (y.alias.lastSent ?? 0) - (x.alias.lastSent ?? 0));
  shown.push(...recent.slice(0, RECENT_ALIASES));
  for (const x of shown) {
    out.push({
      id: `sl:${x.alias.id}`,
      label: aliasLabel(x.alias),
      radio: true,
      checked: x.alias.id === alias,
    });
  }
  if (all.length > shown.length) out.push({ id: "sl:other", label: labels.other });
  if (creatable) out.push({ id: "sl:new", label: labels.create });
  return out;
}

/** The address the draft is sent as: its SimpleLogin alias's, else its identity's, else its account's. */
export function fromAddress(accounts: Account[], from: number, identity: number, alias = 0) {
  const al = alias ? allAliases(accounts).find((x) => x.alias.id === alias)?.alias : undefined;
  if (al) return { email: al.email, title: aliasLabel(al) };
  const a = accounts.find((x) => x.id === from);
  const i = identity ? a?.identities?.find((x) => x.id === identity) : undefined;
  return {
    email: i?.email ?? a?.email,
    title: i?.name ? `${i.name} <${i.email}>` : (i?.email ?? a?.email),
  };
}

/**
 * The header fields: To; Cc, Bcc and Reply-To behind 抄送 · 密送 unless one has a value;
 * the invalid addresses; Subject; From. `frozen` (an operation running) makes them all read-only.
 */
export function Fields({
  ref,
  accounts,
  from,
  identity = 0,
  address: senderAddress,
  onKeepFrom,
  onFrom,
  signatures,
  onSignature,
  alias = 0,
  relay,
  onAlias,
  onNewAlias,
  onPickAlias,
  menu,
  to,
  cc,
  bcc,
  replyTo,
  subject,
  onChange,
  onSearch,
  frozen = false,
  t,
}: {
  ref?: Ref<FieldsHandle>;
  accounts: Account[];
  from: number;
  /** The account's identity the draft is sent as, 0 for the account's own address (ADR 0047). */
  identity?: number;
  address?: string;
  onKeepFrom?(): void;
  onFrom(account: number, identity: number): void;
  /** The signatures a draft can take, and the one chosen (0 for none) to put in it. */
  signatures: SignatureChoice[];
  onSignature(id: number): void;
  /** The SimpleLogin alias the draft is sent from, 0 for none (ADR 0053). */
  alias?: number;
  /**
   * Set, the draft is a reply through an Apple relay alias (ADR 0058): the alias, "" when the mail
   * it answers named none. Unset for any other draft.
   */
  relay?: string;
  /** Sends from alias, through account; set, the From menu has its SimpleLogin section. */
  onAlias?(account: number, alias: number): void;
  /** Asks for a new alias of account to send from. */
  onNewAlias?(account: number): void;
  /** Asks which of all the aliases to send from ("Other alias…"). */
  onPickAlias?(): void;
  /** Shows the accounts and their identities as the system's menu (the pages' PopupMenu). */
  menu: PopupMenu;
  to: string[];
  cc: string[];
  bcc: string[];
  replyTo: string;
  subject: string;
  onChange(e: FieldsEdit): void;
  /** The contacts matching what is typed in an address field. */
  onSearch?(query: string): Promise<ContactHit[]>;
  frozen?: boolean;
  t: T;
}) {
  const id = useId();
  const frozenNow = useRef(frozen); // as the menu returns: the fields may have frozen while it was open
  frozenNow.current = frozen;
  const [pending, setPending] = useState(none);
  const [ccOpen, setCcOpen] = useState(false);
  // The recipients changed elsewhere while an address was being typed: both kept, the clash shown
  // until that text is committed or cleared.
  const [clash, setClash] = useState(false);
  const typing = Object.values(pending).some(Boolean);
  if (clash && !typing) setClash(false);
  const lists: Record<AddressKey, string[]> = { to, cc, bcc, replyTo: replyTo ? [replyTo] : [] };
  const own = fromAddress(accounts, from, identity, alias);
  const relayLabel = relay ? `${relay} · Apple` : t("compose.from.apple_relay");
  const fromEmail =
    relay === undefined ? senderAddress || own.email : relay || t("compose.from.apple_relay");
  const fromTitle =
    relay !== undefined
      ? t("compose.from.apple_relay_help")
      : fromEmail === own.email
        ? own.title
        : fromEmail;
  const aliasLabels = onAlias
    ? {
        header: t("compose.from.alias"),
        other: t("compose.from.other_alias"),
        create: t("compose.from.new_alias"),
      }
    : undefined;

  const set = (k: AddressKey, l: string[]) =>
    onChange(k === "replyTo" ? { replyTo: l.at(-1) ?? "" } : { [k]: l });
  const commitOne = (k: AddressKey, text: string) => {
    setPending((p) => ({ ...p, [k]: "" }));
    const l = commit(text, lists[k], k === "replyTo");
    if (l !== lists[k]) set(k, l);
  };
  useImperativeHandle(ref, () => ({
    commitPending() {
      if (frozen) return;
      for (const k of Object.keys(none) as AddressKey[]) if (pending[k]) commitOne(k, pending[k]);
    },
    replaced() {
      if (typing) setClash(true);
    },
  }));

  const row = (k: string, label: string, control: ReactNode) => (
    <div
      key={k}
      className="col-span-2 grid grid-cols-subgrid items-center gap-x-3 border-b-[0.5px] py-2 text-sm"
    >
      <Label
        htmlFor={`${id}${k}`}
        className="whitespace-nowrap font-normal text-sm text-muted-foreground leading-5"
      >
        {label}
      </Label>
      <div className="flex min-w-0 items-center gap-3">{control}</div>
    </div>
  );
  const address = (k: AddressKey, label: string, placeholder: string, extra?: ReactNode) =>
    row(
      k,
      t(label),
      <>
        <AddressInput
          id={`${id}${k}`}
          list={lists[k]}
          pending={pending[k]}
          onPending={(s) => setPending((p) => ({ ...p, [k]: s }))}
          onCommit={(s) => commitOne(k, s)}
          onRemove={(a) =>
            set(
              k,
              lists[k].filter((x) => x !== a),
            )
          }
          placeholder={t(placeholder)}
          onSearch={onSearch}
          frozen={frozen}
          t={t}
        />
        {extra}
      </>,
    );
  // Text typed in a row keeps it open: a reload that empties the row must not hide what send would commit.
  const showCc =
    ccOpen ||
    cc.length > 0 ||
    bcc.length > 0 ||
    replyTo !== "" ||
    !!(pending.cc || pending.bcc || pending.replyTo);
  const bad = invalid([...to, ...cc, ...bcc, ...lists.replyTo]);

  return (
    <div className="mx-4 grid grid-cols-[minmax(4em,auto)_1fr] text-sm">
      {address(
        "to",
        "compose.to",
        "compose.to.input",
        !showCc && (
          <button
            type="button"
            disabled={frozen}
            className="shrink-0 text-muted-foreground text-sm transition-colors hover:text-foreground disabled:pointer-events-none disabled:text-(--idle)"
            onClick={() => setCcOpen(true)}
          >
            {t("compose.cc_bcc")}
          </button>
        ),
      )}
      {showCc && (
        <>
          {address("cc", "compose.cc", "compose.cc.input")}
          {address("bcc", "compose.bcc", "compose.bcc.input")}
          {address("replyTo", "compose.reply_to", "compose.reply_to.input")}
        </>
      )}
      {bad.length > 0 && (
        <p className="col-span-2 border-b-[0.5px] py-2 text-xs text-destructive">
          {t("compose.invalid", bad.join(", "))}
        </p>
      )}
      {clash && (
        <p role="alert" className="col-span-2 border-b-[0.5px] py-2 text-xs text-destructive">
          {t("compose.recipients_changed")}
        </p>
      )}
      {row(
        "subject",
        t("compose.subject"),
        <Input
          id={`${id}subject`}
          className="h-5.25 flex-1 rounded-none border-0 bg-transparent px-0.5 py-0 text-sm shadow-none focus-visible:ring-0 md:text-sm dark:bg-transparent"
          placeholder={t("compose.subject.input")}
          value={subject}
          readOnly={frozen}
          onChange={(e) => !frozen && onChange({ subject: e.target.value })}
        />,
      )}
      {row(
        "from",
        t("compose.from"),
        // The sending account or identity: the pill is the value; the system's menu lists the
        // accounts and their identities, the one in use checked, as the design's menus are the system's.
        <button
          type="button"
          id={`${id}from`}
          aria-label={t("compose.from.select")}
          title={fromTitle}
          disabled={frozen}
          className="flex h-6 min-w-0 items-center gap-1 rounded-md bg-(--hover-tint) px-2 font-medium text-xs transition-colors hover:bg-(--tint-2) focus-visible:ring-3 focus-visible:ring-ring/50 disabled:pointer-events-none disabled:opacity-50"
          onClick={async (e) => {
            const chosen = await popupUnder(
              menu,
              e.currentTarget,
              fromEntries(
                accounts,
                from,
                identity,
                alias,
                aliasLabels,
                relay === undefined ? undefined : relayLabel,
              ),
            );
            if (!chosen || frozenNow.current) return;
            const [head, rest] = chosen.split(":");
            if (head === "ar") return onKeepFrom?.();
            if (head === "sl") {
              if (rest === "new") onNewAlias?.(newAliasAccount(accounts, from));
              else if (rest === "other") onPickAlias?.();
              else {
                const al = Number(rest);
                if (al !== alias) onAlias?.(aliasAccount(accounts, al, from), al);
                else onKeepFrom?.();
              }
              return;
            }
            const account = Number(head);
            const ident = Number(rest);
            if (account !== from || ident !== identity || alias !== 0 || relay !== undefined)
              onFrom(account, ident);
            else onKeepFrom?.();
          }}
        >
          <span className="min-w-0 truncate">{fromEmail}</span>
          <RiArrowDownSLine className="size-3.5 shrink-0" />
        </button>,
      )}
      {signatures.length > 0 &&
        row(
          "signature",
          t("compose.signature"),
          // The signature to put in this mail, whatever the account's default is: the system's menu
          // lists them, then none. The body shows the one in place.
          <button
            type="button"
            id={`${id}signature`}
            aria-label={t("compose.signature.select")}
            disabled={frozen}
            className="flex h-6 min-w-0 items-center gap-1 rounded-md bg-(--hover-tint) px-2 font-medium text-xs transition-colors hover:bg-(--tint-2) focus-visible:ring-3 focus-visible:ring-ring/50 disabled:pointer-events-none disabled:opacity-50"
            onClick={async (e) => {
              const chosen = await popupUnder(menu, e.currentTarget, [
                ...signatures.map((s) => ({ id: String(s.id), label: s.name })),
                separator,
                { id: "0", label: t("compose.signature.none") },
              ]);
              if (chosen && !frozenNow.current) onSignature(Number(chosen)); // "0" is none
            }}
          >
            <span className="min-w-0 truncate">{t("compose.signature.select")}</span>
            <RiArrowDownSLine className="size-3.5 shrink-0" />
          </button>,
        )}
    </div>
  );
}
