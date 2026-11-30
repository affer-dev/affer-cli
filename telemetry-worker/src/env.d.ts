declare global {
  namespace Cloudflare {
    interface Env {
      ADMIN_TOKEN?: string;
      DATABASE_URL?: string;
    }
  }
}

export {};
