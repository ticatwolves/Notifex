import { Field } from "./form";
import type { components } from "@/api/schema";

type Brand = Partial<components["schemas"]["BrandInput"]>;
const box = "block w-full rounded-xl border-2 border-border bg-panel-2 px-3 py-2 text-sm";

// BrandFields are the brand form's fields: the tenant brand, or an
// application override (where blank means "inherit" and the effective value
// is shown as a hint).
export function BrandFields({ value, inherited }: { value: Brand; inherited?: Brand }) {
  const hint = (v: string | undefined, base?: string) => (inherited ? `Blank inherits${v ? `: ${v}` : " (unset)"}` : base);
  return (
    <>
      <Field name="display_name" label="Display name" maxLength={100} defaultValue={value.display_name} hint={hint(inherited?.display_name)} />
      <Field name="logo_url" label="Logo URL" type="url" pattern="https://.*" maxLength={2048} defaultValue={value.logo_url} hint={hint(inherited?.logo_url, "https only.")} />
      <div className="grid grid-cols-2 gap-4 sm:grid-cols-4">
        {(["primary", "secondary", "background", "text"] as const).map((c) => (
          <Field key={c} name={`color_${c}`} label={`${c[0]!.toUpperCase()}${c.slice(1)} color`} pattern="#[0-9a-fA-F]{6}" maxLength={7}
            defaultValue={value.colors?.[c]} hint={hint(inherited?.colors?.[c], "#RRGGBB")} />
        ))}
      </div>
      <Field name="from_name" label="Email sender name" maxLength={100} defaultValue={value.email?.from_name} hint={hint(inherited?.email?.from_name, "The address comes from the email provider.")} />
      <Field name="reply_to" label="Reply-to address" type="email" maxLength={254} defaultValue={value.email?.reply_to} hint={hint(inherited?.email?.reply_to)} />
      <Field name="support_url" label="Support URL" type="url" pattern="https://.*" maxLength={2048} defaultValue={value.support_url} hint={hint(inherited?.support_url)} />
      <div className="space-y-1">
        <label htmlFor="f-footer" className="block text-sm font-medium">Footer text</label>
        <textarea id="f-footer" name="footer_text" maxLength={2000} defaultValue={value.footer_text} rows={3} className={box} />
      </div>
      <div className="space-y-1">
        <label htmlFor="f-legal" className="block text-sm font-medium">Legal text</label>
        <textarea id="f-legal" name="legal_text" maxLength={4000} defaultValue={value.legal_text} rows={3} className={box} />
      </div>
      <Field name="default_locale" label="Default language" maxLength={16} defaultValue={value.default_locale} hint={hint(inherited?.default_locale, "e.g. en, en-IN, hi")} />
    </>
  );
}
