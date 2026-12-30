# hsub

[English](README.md) · [فارسی](README.fa.md)

یک پنل کوچک برای خروجی‌های **hstun**، شبیه پنل 3x-ui اما فقط برای hstun. میزبان‌ها (نود) و چیزی که روی آن‌ها اجرا می‌شود (اینباند) را می‌شناسد؛
شما کاربر می‌سازید، اینباند به او می‌دهید و هر کاربر یک نشانی اشتراک محرمانه می‌گیرد که PTunnel و عامل hstun وارد می‌کنند. فقط hstun؛ بدون Xray و 3x-ui.

نسخهٔ ۰٫۳٫۰. جزئیات و دستورها به انگلیسی در [README.md](README.md) و [docs/agent.md](docs/agent.md) است (ترجمهٔ کامل فارسی هنوز نوشته نشده).

## نصب سریع

روی سروری که پنل را اجرا می‌کند، با دسترسی root:

```bash
bash <(curl -Ls https://raw.githubusercontent.com/HamidrezaTg/hsub/main/install.sh) install --public-base https://sub.example.org
```

۱. جلوی hsub حتماً TLS بگذارید (نمونه‌ها: `deploy/nginx.example.conf` و `deploy/cloudflared.example.yml`) و پشت پروکسی `trust_proxy = true` بگذارید.

۲. روی هر میزبانی که خروجی hstun دارد عامل را نصب کنید و رشتهٔ اتصال را به پنل بدهید:

```bash
# روی نود
hsub-ctl agent install --listen 100.64.0.9:18490 --allow 100.64.0.0/10
# روی میزبان پنل (رشته را از ورودی استاندارد بدهید؛ توکن نود در آن است)
hsub-ctl node add Jery --join -
hsub-ctl inbound list
```

۳. کاربر بسازید و اینباند بدهید:

```bash
hsub-ctl user add alice --attach Jery/cf --attach Helsinki/app --total 200GB --reset monthly --expire 2027-12-31
hsub-ctl user show alice --url
```

نشانی را فقط از مسیر خصوصی برای همان کاربر بفرستید. سهمیهٔ کل (`--total`) روی مجموع مصرف همهٔ اینباندهای کاربر حساب می‌شود.

## نکات امنیتی

- **خودِ نشانی همان رمز است.** اگر لو رفت: `hsub-ctl user rotate-token alice`.
- hsub فقط HTTP ساده روی loopback می‌دهد؛ حتماً پشت TLS بگذارید.
- فایل کاربران (`/etc/hsub/users.json`) توکن اشتراک، توکن عامل‌های نود و خطوط hstun (کلید کاربر) را دارد؛ دسترسی آن 0600 و مالکش کاربر `hsub` است.
- عامل نود با دسترسی root اجرا می‌شود؛ فقط روی شبکهٔ خصوصی (مثلاً Tailscale) در دسترس بگذارید و `--allow` بدهید.
- نشانی‌ها و توکن‌ها در لاگ نمی‌آیند؛ فقط نام کاربر و نود ثبت می‌شود.

گزارش آسیب‌پذیری: [SECURITY.md](SECURITY.md). مجوز: AGPL-3.0-or-later.
