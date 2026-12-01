using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.IO;
using System.Net;
using System.Runtime.InteropServices;
using System.Text;
using System.Threading;
using System.Web.Script.Serialization;
using System.Windows.Forms;
using Windows.ApplicationModel;
using Windows.ApplicationModel.Activation;
using Windows.ApplicationModel.DataTransfer;

// Recibe lo que Windows manda desde el botón "Compartir" y se lo pasa a Pásalo.
// Es un programa mínimo: no tiene ventana y solo vive unos segundos.
namespace PasaloShare
{
    static class Program
    {
        const int Port = 47611;

        [DllImport("user32.dll")]
        static extern bool AllowSetForegroundWindow(int dwProcessId);

        [STAThread]
        static int Main()
        {
            try
            {
                var activated = AppInstance.GetActivatedEventArgs();
                var share = activated as ShareTargetActivatedEventArgs;
                if (share == null)
                {
                    // Lo abrieron a mano (no desde Compartir): solo abrir Pásalo.
                    EnsurePasalo(null);
                    return 0;
                }

                var op = share.ShareOperation;
                op.ReportStarted();

                var paths = new List<string>();
                if (op.Data.Contains(StandardDataFormats.StorageItems))
                {
                    var items = op.Data.GetStorageItemsAsync().AsTask().GetAwaiter().GetResult();
                    foreach (var item in items)
                    {
                        if (!string.IsNullOrEmpty(item.Path)) paths.Add(item.Path);
                    }
                }
                op.ReportDataRetrieved();

                if (paths.Count == 0)
                {
                    op.ReportError("Pásalo solo envía archivos y carpetas.");
                    return 1;
                }

                EnsurePasalo(paths);
                op.ReportCompleted();
                return 0;
            }
            catch (Exception ex)
            {
                MessageBox.Show("Pásalo no pudo recibir lo que compartiste.\n\n" + ex.Message,
                    "Pásalo", MessageBoxButtons.OK, MessageBoxIcon.Warning);
                return 1;
            }
        }

        static string PasaloExe()
        {
            var local = Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData);
            return Path.Combine(local, "Programs", "Pasalo", "Pasalo.exe");
        }

        // Si Pásalo ya está abierto le entrega los archivos; si no, lo abre y espera.
        static void EnsurePasalo(List<string> paths)
        {
            if (TryOpen(paths)) return;

            var exe = PasaloExe();
            if (!File.Exists(exe))
                throw new FileNotFoundException("No encuentro Pásalo en " + exe + ". Ábrelo una vez y pulsa «Instalar en este equipo».");

            // Se abre a través del Explorador para que Pásalo corra normal y no dentro de este paquete.
            Process.Start(new ProcessStartInfo("explorer.exe", "\"" + exe + "\"") { UseShellExecute = false });

            for (int i = 0; i < 80; i++)
            {
                Thread.Sleep(250);
                if (TryOpen(paths)) return;
            }
            throw new TimeoutException("Pásalo no respondió después de abrirlo.");
        }

        static bool TryOpen(List<string> paths)
        {
            try
            {
                var ping = (HttpWebRequest)WebRequest.Create("http://127.0.0.1:" + Port + "/api/ping");
                ping.Timeout = 1500;
                using (var resp = (HttpWebResponse)ping.GetResponse())
                using (var rd = new StreamReader(resp.GetResponseStream(), Encoding.UTF8))
                {
                    var info = new JavaScriptSerializer().Deserialize<Dictionary<string, object>>(rd.ReadToEnd());
                    object app;
                    if (info == null || !info.TryGetValue("app", out app) || !string.Equals(Convert.ToString(app), "pasalo", StringComparison.Ordinal))
                        return false;
                    object pid;
                    if (info.TryGetValue("pid", out pid) && pid != null)
                        AllowSetForegroundWindow(Convert.ToInt32(pid));
                }

                var body = new JavaScriptSerializer().Serialize(new Dictionary<string, object> { { "paths", paths ?? new List<string>() } });
                var data = Encoding.UTF8.GetBytes(body);
                var req = (HttpWebRequest)WebRequest.Create("http://127.0.0.1:" + Port + "/api/open");
                req.Method = "POST";
                req.ContentType = "application/json";
                req.Timeout = 5000;
                req.ContentLength = data.Length;
                using (var s = req.GetRequestStream()) s.Write(data, 0, data.Length);
                using (var resp = (HttpWebResponse)req.GetResponse())
                    return (int)resp.StatusCode == 200;
            }
            catch (Exception)
            {
                return false;
            }
        }
    }
}
